package platform_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/workspacefs"
)

func TestNonWorktreeTaskKeepsDiffWithoutVerificationSnapshot(t *testing.T) {
	t.Run("direct", func(t *testing.T) { testNonWorktreeChanges(t, false) })
	if runtime.GOOS == "linux" {
		t.Run("native-worker", func(t *testing.T) { testNonWorktreeChanges(t, true) })
	}
}

type snapshotAuthorProvider struct {
	*testProvider
	nativeAuthor bool
}

func (p snapshotAuthorProvider) Probe(ctx context.Context) ([]domain.ProviderStatus, error) {
	out, err := p.testProvider.Probe(ctx)
	out[0].NativeExecution = &domain.NativeExecutionReadiness{Ready: true}
	return out, err
}

func (p snapshotAuthorProvider) SupportsNativeExecution(id string) bool {
	if !p.nativeAuthor {
		return false
	}
	return id == "test"
}

func (snapshotAuthorProvider) InspectNativeWorker(context.Context, domain.NativeWorkerIdentity) (domain.ProcessState, error) {
	return domain.ProcessAbsent, nil
}

type snapshotAuthorRun struct {
	request  domain.RunRequest
	identity domain.ExecutionIdentity
	err      error
}

func receiveSnapshotAuthor(t *testing.T, ready <-chan snapshotAuthorRun) snapshotAuthorRun {
	t.Helper()
	select {
	case value := <-ready:
		if value.err != nil {
			t.Fatal(value.err)
		}
		return value
	case <-time.After(12 * time.Second):
		t.Fatal("expected run did not arrive")
		return snapshotAuthorRun{}
	}
}

func waitSnapshotAuthorState(t *testing.T, service *platform.Service, id domain.ID, state domain.RunState) {
	t.Helper()
	for deadline := time.Now().Add(12 * time.Second); time.Now().Before(deadline); {
		run, err := service.AgentRun(context.Background(), id)
		if err == nil && run.Turn.State == state {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("run %s did not reach %s", id, state)
}

func testNonWorktreeChanges(t *testing.T, native bool) {
	f := newFixture(t)
	workspace := directProjectRoot(t)
	if err := os.WriteFile(filepath.Join(workspace, "app.txt"), []byte("initial content"), 0600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(workspace, ".env"), []byte("unrelated-local-file"), 0600); err != nil {
		t.Fatal(err)
	}
	provider := snapshotAuthorProvider{testProvider: f.p, nativeAuthor: native}
	cfg := f.serviceConfig
	cfg.DataDir = t.TempDir()
	service, err := platform.New(cfg, f.db, provider)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	f.s = service

	project, err := service.CreateProject(f.ctx, domain.ProjectInput{Name: "非工作树项目", RootPath: workspace}, key("non-wt project"))
	if err != nil {
		t.Fatal(err)
	}
	channel, err := service.CreateChannel(f.ctx, project.ID, domain.ChannelInput{Name: "协作"}, key("non-wt channel"))
	if err != nil {
		t.Fatal(err)
	}
	f.scope = domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
	writer := f.member(t, "作者", domain.Permanent)
	task, _ := f.startCodingTask(t, writer)
	a, err := service.StartAttempt(f.ctx, f.scope, task.ID, domain.AttemptInput{}, key("non-wt attempt"))
	if err != nil {
		t.Fatal(err)
	}
	if a.Worktree != nil {
		t.Fatalf("expected non-worktree attempt, got %+v", a.Worktree)
	}

	authorReady := make(chan snapshotAuthorRun, 1)
	authorRelease := make(chan struct{})
	f.p.run = func(ctx context.Context, req domain.RunRequest, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, FinishedAt: &at}
		if err := event(domain.ProviderEvent{Process: &process}); err != nil {
			return receipt, err
		}
		if req.CWD != workspace || (req.NativeScope != nil) != native {
			return receipt, errors.New("工作目录或运行方式不符")
		}
		if native {
			lease := domain.NativeWorkerLease{ScopeHash: req.NativeScope.Fingerprint(), Worker: domain.NativeWorkerIdentity{
				PID: 97, BootID: process.BootID, StartedAt: "author", PIDNamespace: "3", NetworkNamespace: "4", LandlockABI: 6,
			}}
			if err := event(domain.ProviderEvent{NativeWorker: &lease}); err != nil {
				return receipt, err
			}
			receipt.NativeWorker = &domain.NativeWorkerReceipt{Lease: lease, Drained: true}
		}
		if err := event(domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: "author-session"}); err != nil {
			return receipt, err
		}
		identity, err := service.AuthenticateMember(ctx, req.MCPToken)
		if err == nil {
			err = os.WriteFile(filepath.Join(req.CWD, "app.txt"), []byte("updated content"), 0600)
		}
		authorReady <- snapshotAuthorRun{request: req, identity: identity, err: err}
		select {
		case <-authorRelease:
		case <-ctx.Done():
		}
		return receipt, err
	}

	if err := service.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	author := receiveSnapshotAuthor(t, authorReady)
	if author.identity.AttemptID != a.ID {
		t.Fatalf("unexpected author attempt: %+v", author.identity)
	}
	checkSnapshotPending(t, f, a)
	close(authorRelease)
	waitSnapshotAuthorState(t, service, author.identity.TurnID, domain.RunSucceeded)

	if err := os.WriteFile(filepath.Join(workspace, "app.txt"), []byte("live tamper after exit"), 0600); err != nil {
		t.Fatal(err)
	}
	rows, err := service.Changes(f.ctx, f.scope, domain.ChangesQuery{TaskID: task.ID})
	if err != nil || len(rows.Items) != 1 || rows.Items[0].RunID != author.identity.TurnID ||
		rows.Items[0].AttemptID != a.ID || len(rows.Items[0].Files) != 1 || rows.Items[0].Files[0].Path != "app.txt" {
		t.Fatalf("原目录变更记录不符 %+v %v", rows, err)
	}
	diff, err := service.ChangeFile(f.ctx, f.scope.ProjectID, author.identity.TurnID, rows.Items[0].Files[0].Key)
	if err != nil || !strings.Contains(diff.Patch, "-initial content") || !strings.Contains(diff.Patch, "+updated content") {
		t.Fatalf("未保留执行结束时的差异 %q %v", diff.Patch, err)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		completed, err := r.Task(f.scope, task.ID)
		if err != nil {
			return err
		}
		if completed.Status != domain.TaskCompleted || completed.CompletedAttemptID != a.ID || completed.Assignment != nil {
			return errors.New("原目录工作未按负责人回执完成")
		}
		if _, err := r.NativeVerificationTree(f.scope, a.ID); !errors.Is(err, domain.NotFound) {
			t.Errorf("原目录工作仍生成了验证快照记录 %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(cfg.DataDir, "verification-packs")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("原目录工作仍生成了验证包 %v", err)
	}
}

func checkSnapshotPending(t *testing.T, f fixture, a domain.Attempt) {
	t.Helper()
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		task, err := r.Task(f.scope, a.TaskID)
		if err != nil {
			return err
		}
		if task.ActiveAttemptID != a.ID || task.CompletedAttemptID != "" || task.CompletedAt != nil {
			return errors.New("author work completed before the worker exited")
		}
		if _, err := r.NativeVerificationTree(f.scope, a.ID); !errors.Is(err, domain.NotFound) {
			return errors.New("expected no snapshot while author is running")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func checkAuthorSnapshot(t *testing.T, f fixture, dataDir string, a domain.Attempt, turnID domain.ID, file, expected string) {
	t.Helper()
	var pack domain.VerificationTreeRef
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		task, err := r.Task(f.scope, a.TaskID)
		if err != nil {
			return err
		}
		if task.Status != domain.TaskCompleted || task.CompletedAttemptID != a.ID || task.CompletedAt == nil ||
			task.Assignment != nil || task.Revision != a.TaskRevision {
			return errors.New("terminal task is not bound to the author attempt")
		}
		tree, err := r.NativeVerificationTree(f.scope, a.ID)
		if err != nil {
			return err
		}
		if tree.Scope != f.scope || tree.AuthorTurnID != turnID || tree.AttemptID != a.ID ||
			tree.TaskID != a.TaskID || tree.TaskRevision != a.TaskRevision || tree.Seal.Revision == "" ||
			tree.Seal.Tree == "" || tree.Pack.Tree != tree.Seal.Tree {
			return errors.New("terminal snapshot does not match author and sealed tree")
		}
		if a.Worktree != nil {
			revision, err := r.WorktreeRevision(a.ProjectID, a.ID)
			if err != nil || revision != tree.Seal.Revision || tree.Seal.BaseCommit != a.Worktree.BaseCommit {
				return errors.New("snapshot does not match worktree revision and base")
			}
		}
		pack = tree.Pack
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	binding := workspacefs.PinnedVerificationBinding{Scope: f.scope, TaskID: a.TaskID, AttemptID: a.ID}
	root, err := filepath.EvalSymlinks(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(root, "snapshot-check")
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	frozen, err := workspacefs.MaterializePinnedVerification(f.ctx, filepath.Join(root, "verification-packs"), stage, workspacefs.PinnedVerificationRef(pack), binding)
	if err != nil {
		t.Fatal(err)
	}
	defer frozen.Close()
	got, err := os.ReadFile(filepath.Join(frozen.Path, file))
	if err != nil || string(got) != expected {
		t.Fatalf("snapshot includes later edits: got %q, want %q, error %v", got, expected, err)
	}
}
