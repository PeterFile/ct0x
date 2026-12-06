package platform_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/provider"
	"agentworkspace/internal/workspacefs"
)

type volumeFixtureProvider struct {
	*testProvider
	kernel        *provider.Provider
	volumeSupport func() bool
	verifier      bool
}

func (p *volumeFixtureProvider) Probe(ctx context.Context) ([]domain.ProviderStatus, error) {
	out, err := p.testProvider.Probe(ctx)
	if err == nil && p.verifier {
		out[0].NativeExecution = &domain.NativeExecutionReadiness{Ready: true}
	}
	return out, err
}

func (p *volumeFixtureProvider) SupportsNativeVerification(id string) bool {
	return p.verifier && id == "test"
}

func (p *volumeFixtureProvider) SupportsWorktreeVolumeExecution(id string) bool {
	return id == "test" && (p.volumeSupport == nil || p.volumeSupport())
}
func (*volumeFixtureProvider) GatesLaunch(id string) bool      { return id == "test" }
func (p *volumeFixtureProvider) LaunchBootID() (string, error) { return p.kernel.LaunchBootID() }
func (p *volumeFixtureProvider) Inspect(ctx context.Context, id domain.ProcessIdentity) (domain.ProcessState, error) {
	return p.kernel.Inspect(ctx, id)
}

func sleepVolumePeer(ctx context.Context, boot string) (domain.ProcessIdentity, func(), error) {
	cmd := exec.CommandContext(ctx, "/bin/sleep", "90")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return domain.ProcessIdentity{}, nil, err
	}
	stop := func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
	pid := cmd.Process.Pid
	details, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		stop()
		return domain.ProcessIdentity{}, nil, err
	}
	start := details.Proc.P_starttime
	return domain.ProcessIdentity{PID: pid, PGID: pid, BootID: boot, StartedAt: fmt.Sprintf("%d.%d", start.Sec, start.Usec)}, stop, nil
}

func TestProductMacOSVolumeWorktree(t *testing.T) {
	if os.Getenv("AW_TEST_DARWIN_VOLUME") != "1" {
		t.Skip("set AW_TEST_DARWIN_VOLUME=1 to test a freshly created synthetic APFS image")
	}
	for _, scenario := range []string{"apply", "native-edit", "backfill", "readiness-changed", "busy", "lfs", "no-image", "no-worker", "wrong-proof", "rejected-lease"} {
		t.Run(scenario, func(t *testing.T) { testProductMacOSVolumeWorktree(t, scenario) })
	}
}

func TestProductMacOSVolumeThreeWay(t *testing.T) {
	if os.Getenv("AW_TEST_DARWIN_VOLUME") != "1" {
		t.Skip("set AW_TEST_DARWIN_VOLUME=1 to test a freshly created synthetic APFS image")
	}
	testProductMacOSVolumeWorktree(t, "three-way")
}

func testProductMacOSVolumeWorktree(t *testing.T, scenario string) {
	busy := scenario == "busy"
	backfill := scenario == "backfill"
	f := newFixture(t)
	kernel := provider.New("", "", t.TempDir())
	adapter := &volumeFixtureProvider{testProvider: f.p, kernel: kernel, verifier: backfill}
	if scenario == "readiness-changed" {
		var observed atomic.Bool
		observed.Store(true)
		adapter.volumeSupport = func() bool { return observed.Swap(false) }
	}
	data := t.TempDir()
	service, err := platform.New(platform.Config{DataDir: data, MaxActive: 1, MCPURL: "http://127.0.0.1:7310" + domain.MemberMCPPath, MessageRouter: testMessageRouter(fixtureDiscussion)}, f.db, adapter)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	f.s = service
	repo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		args = append([]string{"-C", repo, "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false",
			"-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid"}, args...)
		cmd := exec.Command("/usr/bin/git", args...)
		cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + data, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	var lines strings.Builder
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&lines, "line %02d\n", i)
	}
	old := lines.String()
	next := strings.ReplaceAll(strings.ReplaceAll(old, "line 02", "fix near start"), "line 36", "fix near end")
	if err := os.WriteFile(filepath.Join(repo, "fixture.txt"), []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "fixture.txt")
	if scenario == "lfs" {
		if err := os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("fixture.txt filter=lfs\n"), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", ".gitattributes")
	}
	git("commit", "-qm", "fixture")
	base := git("rev-parse", "HEAD")
	project, err := service.CreateProject(f.ctx, domain.ProjectInput{RootPath: repo, Name: "合成卷项目"}, key("volume project"))
	if err != nil {
		t.Fatal(err)
	}
	channel, err := service.CreateChannel(f.ctx, project.ID, domain.ChannelInput{Name: "编码"}, key("volume channel"))
	if err != nil {
		t.Fatal(err)
	}
	f.scope = domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
	member := f.member(t, "卷内执行", domain.Permanent)
	task, grant := f.authorizeWrite(t, member, repo)
	attempt, err := service.StartAttempt(f.ctx, f.scope, task.ID, domain.AttemptInput{}, key("run in volume"))
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(data, "worktree-volumes")
	packPath := filepath.Join(data, "verification-packs")
	if backfill {
		if err := os.WriteFile(packPath, []byte("prevent capture until request"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if scenario == "no-image" {
		if err := os.Mkdir(dir, 0500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.Chmod(dir, 0700); err != nil {
				t.Error(err)
			}
		})
	}
	t.Cleanup(func() {
		if scenario == "no-image" {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		volume, err := workspacefs.InspectWorktreeVolume(ctx, dir, attempt.ID)
		if errors.Is(err, os.ErrNotExist) {
			return
		}
		if err == nil && volume.Mount == workspacefs.WorktreeVolumeWriteMount {
			volume, err = workspacefs.SealWorktreeVolume(ctx, dir, attempt.ID, volume.Generation)
		}
		if err == nil && volume.Mount == workspacefs.WorktreeVolumeReadMount {
			_, err = workspacefs.UnmountWorktreeVolumeReview(ctx, dir, attempt.ID, volume.Generation)
		}
		if err != nil {
			t.Errorf("cleanup synthetic volume: %v", err)
		}
	})
	type fixtureResult struct {
		runID      domain.ID
		hold       *os.File
		control    domain.ProcessIdentity
		stopWorker func()
		err        error
	}
	results := make(chan fixtureResult, 1)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (receipt domain.ExecutionReceipt, err error) {
		if req.WorktreeVolume == nil {
			return domain.ExecutionReceipt{State: domain.RunNotStarted}, nil
		}
		var result fixtureResult
		defer func() { result.err = err; results <- result }()
		if req.NativeScope == nil || len(req.NativeScope.Roots) != 1 ||
			!req.NativeScope.Roots[0].Writable || req.CWD != req.WorktreeVolume.WritableRoot ||
			req.CWD == req.WorktreeVolume.ReviewRoot {
			return receipt, errors.New("unexpected volume route")
		}
		boot, err := adapter.LaunchBootID()
		if err != nil {
			return receipt, err
		}
		control, stopControl, err := sleepVolumePeer(ctx, boot)
		if err != nil {
			return receipt, err
		}
		defer stopControl()
		result.control = control
		if err := emit(domain.ProviderEvent{Process: &control}); err != nil {
			return receipt, fmt.Errorf("persist control: %w", err)
		}
		if scenario == "no-worker" || scenario == "wrong-proof" {
			proof := &domain.WorktreeVolumeLaunchStopped{
				Generation: req.WorktreeVolume.Generation, ScopeHash: req.NativeScope.Fingerprint(), Control: control,
			}
			if scenario == "wrong-proof" {
				proof.ScopeHash = strings.Repeat("0", 64)
			}
			return domain.ExecutionReceipt{State: domain.RunNotStarted, Process: control, WorktreeVolumeLaunchStopped: proof}, nil
		}
		worker, stopWorker, err := sleepVolumePeer(ctx, boot)
		if err != nil {
			return receipt, err
		}
		defer func() {
			if !busy || err != nil {
				stopWorker()
			}
		}()
		at := time.Now().UTC()
		lease := &domain.WorktreeVolumeLease{Generation: req.WorktreeVolume.Generation, ScopeHash: req.NativeScope.Fingerprint(), Control: control, Worker: worker}
		if scenario == "rejected-lease" {
			if _, err := service.CancelAttempt(ctx, project.ID, attempt.ID, key("cancel during worker admission")); err != nil {
				return receipt, err
			}
			if err := emit(domain.ProviderEvent{WorktreeVolumeLease: lease}); !errors.Is(err, domain.PreconditionFailed) {
				return receipt, fmt.Errorf("worker lease should be refused after cancellation: %v", err)
			}
			return domain.ExecutionReceipt{State: domain.RunUnknown, Process: control}, nil
		}
		if err := emit(domain.ProviderEvent{WorktreeVolumeLease: lease, AcceptedAt: &at, NativeSessionID: "volume-fixture"}); err != nil {
			return receipt, fmt.Errorf("persist worker lease: %w", err)
		}
		identity, err := service.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return receipt, err
		}
		var artifacts []domain.ArtifactRef
		if scenario == "native-edit" {
			if err := os.WriteFile(filepath.Join(req.CWD, "fixture.txt"), []byte(next), 0600); err != nil {
				return receipt, err
			}
		} else {
			call := domain.MemberCall{Name: domain.ToolPublishArtifact, PayloadSHA256: key("write volume text").PayloadSHA256,
				Input: domain.ToolPublishInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "write"}, PublishInput: domain.PublishInput{
					Name: "修复", Content: &next, WriteGrantID: grant.ID, WritePath: "fixture.txt", ExpectedHash: key(old).PayloadSHA256,
				}}}
			value, err := service.CallMemberTool(ctx, identity, call)
			if err != nil {
				return receipt, err
			}
			output := value.(domain.ArtifactVersion)
			artifacts = []domain.ArtifactRef{{ArtifactID: output.ArtifactID, VersionID: output.ID}}
		}
		result.runID = identity.TurnID
		if !busy {
			live, err := service.WorktreeReview(ctx, project.ID, attempt.ID, domain.WorktreeReviewQuery{})
			if err != nil || live.ApplyAllowed || live.Revision == "" || len(live.Files) != 1 {
				return receipt, fmt.Errorf("live worktree must expose a file with a read revision and no apply permission: %+v, %w", live, err)
			}
			diff, err := service.WorktreeDiffFile(ctx, project.ID, attempt.ID, live.Revision, live.Files[0].Key, 0, "")
			if err != nil || strings.Count(diff.Patch, "\n@@ ") != 2 {
				return receipt, fmt.Errorf("live worktree must show both hunks: %w", err)
			}
			t.Log("live worktree reported two hunks before the execution fence")
		}
		input := domain.ToolSubmitInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "submit"}, Summary: "合成修复", Artifacts: artifacts}
		call := domain.MemberCall{Name: domain.ToolSubmitResult, PayloadSHA256: key("submit volume worktree").PayloadSHA256}
		for _, assertion := range []*domain.ID{&task.ID, nil} {
			input.TaskAssertion = assertion
			call.Input = input
			staged, err := service.CallMemberTool(ctx, identity, call)
			entry, ok := staged.(domain.Submission)
			if err != nil || !ok || !entry.Pending || entry.ID != "" || entry.TaskID != task.ID || entry.AttemptID != attempt.ID || entry.SubmittedBy != member.ID {
				return receipt, fmt.Errorf("defer and replay submission until the worktree is sealed: %+v, %w", staged, err)
			}
		}
		if scenario == "native-edit" {
			for _, wrong := range []domain.ID{"other-task", ""} {
				input.TaskAssertion = &wrong
				call.Input = input
				if _, err := service.CallMemberTool(ctx, identity, call); !errors.Is(err, domain.Forbidden) {
					return receipt, fmt.Errorf("conflicting task assertion must be rejected before replay: %w", err)
				}
			}
			input.TaskAssertion, input.Summary = nil, "改变原摘要"
			call.Input = input
			if _, err := service.CallMemberTool(ctx, identity, call); !errors.Is(err, domain.Conflict) {
				return receipt, fmt.Errorf("changed request reused a submission idempotency key: %w", err)
			}
			legacyHash := key(fmt.Sprintf(`{"idempotency_key":"submit","task_id":%q,"summary":"合成修复"}`, task.ID)).PayloadSHA256
			if err := f.db.View(ctx, func(r domain.Reader) error {
				prior, err := r.Idempotency(domain.IdempotencyRecord{Operation: "mcp:submit_result", ScopeID: identity.TurnID,
					ActorID: member.ID, Key: "submit", PayloadSHA256: legacyHash})
				if err != nil || prior == nil || len(prior.Result) == 0 {
					return fmt.Errorf("stored submission cannot replay the legacy digest: %+v, %w", prior, err)
				}
				return nil
			}); err != nil {
				return receipt, err
			}
		}
		if rows, err := service.Submissions(ctx, f.scope, task.ID, domain.PageQuery{}); err != nil || len(rows.Items) != 0 {
			return receipt, fmt.Errorf("unsealed worktree must not create a submission: %+v, %w", rows, err)
		}
		if busy {
			result.stopWorker = stopWorker
			result.hold, err = os.OpenFile(filepath.Join(req.CWD, "fixture.txt"), os.O_WRONLY, 0)
			if err != nil {
				return receipt, err
			}
		}
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: control, WorktreeVolumeLease: lease,
			Provider: &domain.ProviderRunEvidence{Trust: domain.TrustedLocal}, FinishedAt: &at}, nil
	}
	if err := service.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	waitAttempt := func(state domain.RunState) domain.Attempt {
		t.Helper()
		deadline := time.Now().Add(35 * time.Second)
		for {
			var actual domain.Attempt
			err := f.db.View(f.ctx, func(r domain.Reader) error {
				var err error
				actual, err = r.Attempt(project.ID, attempt.ID)
				return err
			})
			if err == nil && actual.State == state {
				return actual
			}
			if actual.State == domain.RunUnknown && state != domain.RunUnknown || time.Now().After(deadline) {
				t.Fatalf("expected attempt state %s, observed %s: %v", state, actual.State, err)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	if scenario == "lfs" || scenario == "no-image" {
		actual := waitAttempt(domain.RunNotStarted)
		record, err := readFixtureVolumeRecord(f, attempt.ID)
		if err != nil || record.LaunchInvoked || record.Lease != nil || record.ObservedLease != nil || actual.Worktree != nil {
			t.Fatalf("unlaunched allocation state: %+v %+v %v", actual, record, err)
		}
		if scenario == "lfs" && (record.Generation == "" || record.Fence != string(workspacefs.WorktreeVolumeOrdinaryDetach)) {
			t.Fatalf("failed checkout did not ordinarily detach its real APFS image: %+v", record)
		}
		if scenario == "no-image" && (record.Generation != "" || record.Fence != string(workspacefs.WorktreeVolumeUnexposedUnmounted)) {
			t.Fatalf("pre-image failure did not prove allocation absence: %+v", record)
		}
		assertFixtureVolumeClaimCount(t, f, actual.TurnID, 0)
		select {
		case got := <-results:
			t.Fatalf("provider ran before checkout was ready: %+v", got)
		default:
		}
		t.Logf("allocation failed before provider launch, confirmed fence %s", record.Fence)
		return
	}
	var result fixtureResult
	select {
	case result = <-results:
		if result.err != nil {
			t.Fatal(result.err)
		}
	case <-time.After(35 * time.Second):
		t.Fatal("worktree volume run did not enter the synthetic provider")
	}
	if scenario == "no-worker" || scenario == "wrong-proof" || scenario == "rejected-lease" {
		if scenario == "no-worker" {
			actual := waitAttempt(domain.RunNotStarted)
			assertFixtureVolumeClaimCount(t, f, actual.TurnID, 0)
			t.Log("verified stopped controller with no worker and retired its write grant")
			return
		}
		actual := waitAttempt(domain.RunUnknown)
		assertFixtureVolumeClaimCount(t, f, actual.TurnID, 1)
		record, err := readFixtureVolumeRecord(f, attempt.ID)
		if err != nil || record.Lease != nil || (record.ObservedLease != nil) != (scenario == "rejected-lease") {
			t.Fatalf("wrong or rejected worker must remain unadmitted: %+v %v", record, err)
		}
		in := domain.ReconcileInput{Process: result.control, Mode: domain.ReconcileNoWriteOps}
		reconciled, err := service.ReconcileAttempt(f.ctx, project.ID, attempt.ID, in, key("reconcile incomplete launch"))
		if scenario == "wrong-proof" {
			if !errors.Is(err, domain.PreconditionFailed) {
				t.Fatalf("wrong scope unexpectedly authorized reconciliation: %v", err)
			}
			assertFixtureVolumeClaimCount(t, f, actual.TurnID, 1)
			return
		}
		if err != nil || reconciled.Attempt.State != domain.RunAbortedAfterCrash {
			t.Fatalf("observed worker should support independent reconciliation: %+v %v", reconciled, err)
		}
		assertFixtureVolumeClaimCount(t, f, actual.TurnID, 0)
		t.Log("reconciled both observed process groups without granting worker admission")
		return
	}
	if result.hold != nil {
		defer result.hold.Close()
	}
	if result.stopWorker != nil {
		defer result.stopWorker()
	}
	claimCount := func() int {
		t.Helper()
		var count int
		if err := f.db.View(f.ctx, func(r domain.Reader) error {
			claims, err := r.Claims(result.runID)
			count = len(claims)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return count
	}
	state := domain.RunSucceeded
	if busy {
		state = domain.RunUnknown
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		run, err := service.AgentRun(f.ctx, result.runID)
		if err == nil && run.State == state {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected terminal state %s: %+v %v", state, run, err)
		}
		time.Sleep(25 * time.Millisecond)
	}
	record, err := readFixtureVolumeRecord(f, attempt.ID)
	if err != nil || record.BaseCommit != base || record.Lease == nil || record.Lease.Control != result.control {
		t.Fatalf("persistent volume record: %+v %v", record, err)
	}
	if busy {
		in := domain.ReconcileInput{Process: result.control, Mode: domain.ReconcileNoWriteOps}
		if _, err := service.ReconcileAttempt(f.ctx, project.ID, attempt.ID, in, key("live worker confirmation")); !errors.Is(err, domain.PreconditionFailed) || claimCount() != 1 {
			t.Fatalf("live worker should retain workspace claim: %v", err)
		}
		result.stopWorker()
		if _, err := service.ReconcileAttempt(f.ctx, project.ID, attempt.ID, in, key("busy volume confirmation")); !errors.Is(err, domain.PreconditionRequired) || claimCount() != 1 {
			t.Fatalf("busy volume should retain workspace claim: %v", err)
		}
		if err := result.hold.Close(); err != nil {
			t.Fatal(err)
		}
		_, err := service.ReconcileAttempt(f.ctx, project.ID, attempt.ID, in, key("volume changes"))
		var problem domain.Problem
		if !errors.As(err, &problem) || problem.Code != domain.PreconditionRequired || problem.NativeReview == nil ||
			problem.NativeReview.Count != 1 || claimCount() != 1 {
			t.Fatalf("explicit read-only evidence required: %+v %v", problem, err)
		}
		in.Mode, in.NativeRevision = domain.ReconcileConfirmedWrite, problem.NativeReview.Revision
		settled, err := service.ReconcileAttempt(f.ctx, project.ID, attempt.ID, in, key("confirm frozen volume changes"))
		if err != nil || settled.Attempt.State != domain.RunFailedReconciled || claimCount() != 0 {
			t.Fatalf("reconcile sealed volume: %+v %v", settled, err)
		}
		if rows, err := service.Submissions(f.ctx, f.scope, task.ID, domain.PageQuery{}); err != nil || len(rows.Items) != 0 {
			t.Fatalf("unconfirmed run must not publish the pending submission: %+v, %v", rows, err)
		}
		t.Logf("busy write lease retained, then recovered snapshot %s", in.NativeRevision)
		return
	}
	if claimCount() != 0 || record.Fence != string(workspacefs.WorktreeVolumeOrdinaryDetach) || record.Snapshot == "" || record.Tree == "" {
		t.Fatalf("terminal volume state: %+v", record)
	}
	if _, err := os.Stat(filepath.Join(record.WritableRoot, "fixture.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("retired writable path: %v", err)
	}
	if handle, err := os.OpenFile(filepath.Join(record.ReviewRoot, "fixture.txt"), os.O_WRONLY, 0); !errors.Is(err, unix.EROFS) {
		if handle != nil {
			_ = handle.Close()
		}
		t.Fatalf("file on review volume is writable: %v", err)
	}
	rows, err := service.Submissions(f.ctx, f.scope, task.ID, domain.PageQuery{})
	if err != nil || len(rows.Items) != 1 || rows.Items[0].Pending || rows.Items[0].SubmittedBy != member.ID || rows.Items[0].AttemptID != attempt.ID {
		t.Fatalf("expected sealed author submission: %+v, %v", rows, err)
	}
	submission := rows.Items[0]
	if scenario == "native-edit" && len(submission.Artifacts) != 0 {
		t.Fatalf("native-edit submission required a published artifact: %+v", submission.Artifacts)
	}
	if backfill {
		err := f.db.View(f.ctx, func(r domain.Reader) error {
			turn, err := r.Turn(result.runID)
			if err != nil {
				return err
			}
			_, err = r.NativeVerificationTree(turn.Scope, attempt.ID)
			return err
		})
		if !errors.Is(err, domain.NotFound) {
			t.Fatalf("expected historical author without a pack: %v", err)
		}
		if err := os.Remove(packPath); err != nil {
			t.Fatal(err)
		}
		verifier := f.member(t, "独立验证者", domain.Permanent)
		candidates, err := service.VerificationCandidates(f.ctx, f.scope, task.ID, submission.ID, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, entry := range candidates.Page.Items {
			if entry.ID == verifier.ID {
				found = true
			}
		}
		if !found {
			t.Fatal("sealed APFS submission is missing a candidate before publication of the pack")
		}
		if _, err := service.RequestVerification(f.ctx, f.scope, task.ID, domain.VerificationRequestInput{SubmissionID: submission.ID, VerifierMemberID: verifier.ID}, key("verify pre-existing sealed author volume")); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		turn, err := r.Turn(result.runID)
		if err != nil {
			return err
		}
		tree, err := r.NativeVerificationTree(turn.Scope, attempt.ID)
		if err != nil {
			return err
		}
		pin, err := r.NativeVerificationSubmission(turn.Scope, submission.ID)
		if err != nil {
			return err
		}
		if tree.AuthorVolume.Generation != record.Generation || tree.AuthorVolume.Snapshot != record.Snapshot || tree.Pack.Tree != record.Tree ||
			pin.SubmissionID != submission.ID || pin.Revision != tree.Seal.Revision || pin.Pack != tree.Pack {
			return errors.New("pending submission lost its sealed APFS verification pack")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Review(f.ctx, f.scope, task.ID, domain.ReviewInput{SubmissionID: submission.ID, Outcome: domain.ReviewAccepted},
		key("accept volume worktree")); err != nil {
		t.Fatal(err)
	}
	review, err := service.WorktreeReview(f.ctx, project.ID, attempt.ID, domain.WorktreeReviewQuery{})
	if err != nil || !review.ApplyAllowed || len(review.Files) != 1 {
		t.Fatalf("review sealed volume: %+v %v", review, err)
	}
	diff, err := service.WorktreeDiffFile(f.ctx, project.ID, attempt.ID, review.Revision, review.Files[0].Key, 0, "")
	if err != nil || strings.Count(diff.Patch, "\n@@ ") != 2 {
		t.Fatalf("review sealed volume hunks: %+v %v", diff, err)
	}
	input := domain.WorktreeApplyInput{Revision: review.Revision}
	target, expected := base, next
	if scenario == "three-way" {
		change := strings.ReplaceAll(old, "line 20", "source advance")
		if err := os.WriteFile(filepath.Join(repo, "fixture.txt"), []byte(change), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", "fixture.txt")
		git("commit", "-qm", "advance source independently")
		target = git("rev-parse", "HEAD")
		plan, err := service.WorktreeThreeWay(f.ctx, project.ID, attempt.ID, review.Revision)
		if err != nil || plan.State != domain.WorktreeMergeReady || plan.TargetCommit != target || plan.BaseCommit != base ||
			git("rev-parse", "HEAD") != target || git("status", "--porcelain") != "" {
			t.Fatalf("read-only three-way plan for sealed volume: %+v %v", plan, err)
		}
		input.Mode, input.MergeVersion = domain.WorktreeApplyThreeWay, plan.Version
		expected = strings.ReplaceAll(next, "line 20", "source advance")
	}
	applied, err := service.ApplyWorktree(f.ctx, project.ID, attempt.ID, input, key("apply volume worktree"))
	tree := git("rev-parse", "HEAD^{tree}")
	if err != nil || !applied.Applied || ((tree == record.Tree) != (scenario != "three-way")) || git("rev-parse", "HEAD^") != target {
		t.Fatalf("merge must use the reviewed volume and exact target parent: %+v %v", applied, err)
	}
	if got, err := os.ReadFile(filepath.Join(repo, "fixture.txt")); err != nil || string(got) != expected {
		t.Fatalf("target file: %q %v", got, err)
	}
	if released, err := service.ReleaseWorktree(f.ctx, project.ID, attempt.ID, key("release volume")); err != nil || released.Worktree.State != domain.WorktreeReleased {
		t.Fatalf("release sealed volume: %+v %v", released, err)
	}
	t.Logf("applied snapshot=%s tree=%s commit=%s", record.Snapshot, record.Tree, git("rev-parse", "HEAD"))
}

func assertFixtureVolumeClaimCount(t *testing.T, f fixture, turnID domain.ID, want int) {
	t.Helper()
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		claims, err := r.Claims(turnID)
		if len(claims) != want {
			t.Errorf("expected %d volume claims, got %d", want, len(claims))
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func readFixtureVolumeRecord(f fixture, attemptID domain.ID) (domain.WorktreeVolumeRecord, error) {
	var record domain.WorktreeVolumeRecord
	err := f.db.View(f.ctx, func(r domain.Reader) error {
		var err error
		record, err = r.WorktreeVolumeRecord(f.scope.ProjectID, attemptID)
		return err
	})
	return record, err
}
