package platform

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/store"
	"agentworkspace/internal/workspacefs"
)

type interruptedProjectEdit struct {
	service                *Service
	turn                   domain.Turn
	input                  domain.ReconcileInput
	inspect                atomic.Value
	target, work, recovery string
}

func restartProjectEdit(t *testing.T, install, cancel bool, providerID string) *interruptedProjectEdit {
	t.Helper()
	return restartProjectEditWithReceipt(t, install, cancel, providerID, false)
}

func restartProjectEditWithReceipt(t *testing.T, install, cancel bool, providerID string, noWrites bool) *interruptedProjectEdit {
	t.Helper()
	data := claimDirectory(t, t.TempDir()).Path
	dbPath := filepath.Join(data, "workspace.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	source := claimDirectory(t, t.TempDir())
	turn := viewClaimTurns(t, db, source, false)[0]
	dir := filepath.Join(data, "parallel", string(turn.ID))
	work := claimDirectory(t, filepath.Join(dir, "work"))
	recovery := claimDirectory(t, filepath.Join(dir, "recovery")).Path
	if err := db.Update(t.Context(), func(tx domain.Transaction) error {
		if providerID != "" {
			if err := tx.SaveTurnRoute(turn.ID, domain.ExecutionRoute{ProviderID: providerID}); err != nil {
				return err
			}
		}
		if err := claimProjectView(tx, turn, work); err != nil {
			return err
		}
		turn.Process = domain.ProcessIdentity{PID: 128, PGID: 128, StartedAt: "start", BootID: "batch-fixture-boot"}
		at := now()
		turn.State, turn.AcceptedAt = domain.RunRunning, &at
		if noWrites {
			turn.State = domain.RunUnknown
			turn.Receipt = &domain.ExecutionReceipt{State: domain.RunUnknown, AcceptedAt: &at, Process: turn.Process, WriteEvidence: domain.WriteNoneConfirmed}
		}
		if cancel {
			turn.State, turn.CancelRequestedAt = domain.RunCancelRequested, &at
		}
		return tx.UpdateTurn(turn, turn.ClaimToken)
	}); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(source.Path, "report")
	if err := os.WriteFile(target, []byte("draft"), 0600); err != nil {
		t.Fatal(err)
	}
	view, err := workspacefs.PrepareProjectView(t.Context(), source, work, recovery)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work.Path, "report"), []byte("agent"), 0600); err != nil {
		t.Fatal(err)
	}
	if install {
		if _, _, err := view.Changes(t.Context(), nil); err != nil {
			t.Fatal(err)
		}
		before, after, err := view.Read(t.Context(), "report")
		if err != nil {
			t.Fatal(err)
		}
		edit := workspacefs.ProjectEdit{Path: "report", Before: (*workspacefs.ProjectFile)(before), After: (*workspacefs.ProjectFile)(after)}
		result, err := workspacefs.ApplyProjectEdit(t.Context(), source, edit, recovery)
		if err != nil || !result.Applied {
			t.Fatalf("未写入项目 %v", err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reopened.Close() })
	f := &interruptedProjectEdit{turn: turn, target: target, work: work.Path, recovery: recovery,
		input: domain.ReconcileInput{Process: turn.Process, Mode: domain.ReconcileNoWriteOps}}
	f.inspect.Store(domain.ProcessAbsent)
	f.service, err = New(Config{DataDir: data}, reopened, batchFixtureProvider{inspection: &f.inspect})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.service.Close() })
	if err := f.service.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.check(t, domain.RunUnknown)
	return f
}

func (f *interruptedProjectEdit) reconcile(t *testing.T, key string) (domain.ReconcileResult, error) {
	t.Helper()
	return f.service.ReconcileAttempt(t.Context(), f.turn.ProjectID, f.turn.ID, f.input, domain.Mutation{Key: key, PayloadSHA256: hash(key)})
}

func (f *interruptedProjectEdit) check(t *testing.T, state domain.RunState) {
	t.Helper()
	want, wakeState := 0, domain.WakeupSettled
	if state == domain.RunUnknown {
		want, wakeState = 2, domain.WakeupClaimed
	}
	if err := f.service.read(t.Context(), func(r domain.Reader) error {
		turn, err := r.Turn(f.turn.ID)
		if err != nil || turn.State != state || (turn.Receipt != nil) != (f.turn.Receipt != nil) {
			t.Fatalf("运行状态 %s，预期 %s，回执 %v，错误 %v", turn.State, state, turn.Receipt, err)
		}
		wake, err := r.Wakeup(turn.WakeupID)
		if err != nil || wake.State != wakeState || wake.RetryOfTurnID != "" || wake.RetryCount != 0 {
			t.Fatalf("原投递状态不符 %+v %v", wake, err)
		}
		roots, err := r.AllClaimedExecutionRoots()
		if err != nil || len(roots) != want {
			t.Fatalf("项目和副本占用 %v，预期 %d，错误 %v", roots, want, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestProjectViewReconcileConflictingNoWriteReceipt(t *testing.T) {
	f := restartProjectEditWithReceipt(t, true, false, "batch-fixture", true)
	err := f.service.reconcileInterruptedRun(t.Context(), f.turn)
	if err != nil && !errors.Is(err, domain.PreconditionFailed) {
		t.Fatal(err)
	}
	f.check(t, domain.RunUnknown)
	_, err = f.reconcile(t, "preview")
	var problem domain.Problem
	if !errors.As(err, &problem) || problem.Code != domain.PreconditionRequired || problem.NativeReview == nil ||
		!slices.Equal(problem.NativeReview.Paths, []string{"report"}) {
		t.Fatalf("原项目已写入，必须先复核文件：%v", err)
	}
	f.input.Mode, f.input.NativeRevision = domain.ReconcileConfirmedWrite, problem.NativeReview.Revision
	if _, err := f.reconcile(t, "checked"); err != nil {
		t.Fatal(err)
	}
	f.check(t, domain.RunFailedReconciled)
}

func TestProjectViewReconcileRequiresExecutionRoute(t *testing.T) {
	f := restartProjectEdit(t, true, false, "")
	if _, err := f.reconcile(t, "missing-route"); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("missing execution route: %v", err)
	}
	f.check(t, domain.RunUnknown)
}

func TestProjectViewReconcileAfterLostReceipt(t *testing.T) {
	f := restartProjectEdit(t, true, false, "batch-fixture")
	f.inspect.Store(domain.ProcessMatching)
	if _, err := f.reconcile(t, "live"); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("进程未退出 %v", err)
	}
	f.inspect.Store(domain.ProcessAbsent)
	review := func(key string) string {
		t.Helper()
		_, err := f.reconcile(t, key)
		var problem domain.Problem
		if !errors.As(err, &problem) || problem.Code != domain.PreconditionRequired || problem.NativeReview == nil ||
			problem.NativeReview.Count != 1 || !slices.Equal(problem.NativeReview.Paths, []string{"report"}) || len(problem.NativeReview.Revision) != 64 {
			t.Fatalf("未要求核对本轮写入 %+v %v", problem.NativeReview, err)
		}
		f.check(t, domain.RunUnknown)
		return problem.NativeReview.Revision
	}
	revision := review("preview")
	if err := os.WriteFile(filepath.Join(filepath.Dir(f.target), "other"), []byte("user"), 0600); err != nil {
		t.Fatal(err)
	}
	if again := review("preview"); again != revision {
		t.Fatal("无关文件改变了本轮核对版本")
	}
	f.input.Mode, f.input.NativeRevision = domain.ReconcileConfirmedWrite, revision
	if err := os.WriteFile(f.target, []byte("user revision"), 0600); err != nil {
		t.Fatal(err)
	}
	if f.input.NativeRevision = review("stale"); f.input.NativeRevision == revision {
		t.Fatal("文件变更后旧确认仍有效")
	}
	result, err := f.reconcile(t, "confirmed")
	if err != nil || result.AuditID == "" || result.Mode != domain.ReconcileConfirmedWrite {
		t.Fatalf("确认未完成 %+v %v", result, err)
	}
	again, err := f.reconcile(t, "confirmed")
	if err != nil || again.AuditID != result.AuditID {
		t.Fatalf("重复确认未沿用回执 %+v %v", again, err)
	}
	if _, err := f.reconcile(t, "new request"); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("重复结算了已关闭的轮次 %v", err)
	}
	f.check(t, domain.RunFailedReconciled)
	for name, want := range map[string]string{f.target: "user revision", filepath.Join(f.work, "report"): "agent", filepath.Join(f.recovery, "base", "report"): "draft"} {
		if data, err := os.ReadFile(name); err != nil || string(data) != want {
			t.Fatalf("对账改写或清理了 %s %q %v", name, data, err)
		}
	}
}

func TestProjectViewReconcileMissingEvidence(t *testing.T) {
	f := restartProjectEdit(t, true, true, "batch-fixture")
	items, err := filepath.Glob(filepath.Join(f.recovery, "apply-*", "intent.json"))
	if err != nil || len(items) != 1 {
		t.Fatalf("未保留本轮写入记录 %v %v", items, err)
	}
	for _, file := range []string{items[0], filepath.Join(filepath.Dir(items[0]), "current"), filepath.Dir(items[0]), filepath.Join(f.recovery, "base"), f.recovery, f.work} {
		removed := filepath.Join(filepath.Dir(f.recovery), "missing")
		if err := os.Rename(file, removed); err != nil {
			t.Fatal(err)
		}
		_, err = f.reconcile(t, "missing")
		if !errors.Is(err, domain.PreconditionFailed) || !strings.Contains(err.Error(), "recovery") {
			t.Fatalf("缺少 %s 时未保留占用并提示恢复位置 %v", file, err)
		}
		f.check(t, domain.RunUnknown)
		if err := os.Rename(removed, file); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{filepath.Join(filepath.Dir(items[0]), "current"), filepath.Join(f.work, "report"), filepath.Join(f.recovery, "base", "report")} {
		before, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte("other"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err = f.reconcile(t, "changed"); !errors.Is(err, domain.PreconditionFailed) {
			t.Fatalf("未核实变更的恢复文件 %s %v", name, err)
		}
		f.check(t, domain.RunUnknown)
		if err := os.WriteFile(name, before, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(items[0], []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.reconcile(t, "torn"); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("接受了不完整的写入记录 %v", err)
	}
	f.check(t, domain.RunUnknown)
}

func TestProjectViewReconcileUninstalledCopy(t *testing.T) {
	f := restartProjectEdit(t, false, true, "batch-fixture")
	if _, err := f.reconcile(t, "cancel"); err != nil {
		t.Fatal(err)
	}
	f.check(t, domain.RunAbortedAfterCrash)
	if data, err := os.ReadFile(f.target); err != nil || string(data) != "draft" {
		t.Fatalf("对账写回了未发布的副本 %q %v", data, err)
	}
}
