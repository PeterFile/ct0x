//go:build darwin

package platform_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/provider"
	"agentworkspace/internal/workspacefs"
)

func TestMacOSVolumeMCPDeleteReceiptLossReconcilesAcrossReadOnlyRemount(t *testing.T) {
	f := newFixture(t)
	receipts := &withheldWorkspaceReceiptStore{Store: f.db}
	kernel := provider.New("", "", t.TempDir())
	adapter := &volumeFixtureProvider{testProvider: f.p, kernel: kernel}
	data := t.TempDir()
	cfg := f.serviceConfig
	cfg.DataDir = data
	cfg.MaxActive = 1
	service, err := platform.New(cfg, receipts, adapter)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	f.s = service

	repo := t.TempDir()
	runGit := func(dir string, args ...string) string {
		t.Helper()
		full := append([]string{"-C", dir, "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false",
			"-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid"}, args...)
		cmd := exec.Command("/usr/bin/git", full...)
		cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + data, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit(repo, "init", "-q")
	victimBytes := []byte("apfs-volume-delete-victim\n")
	if err := os.WriteFile(filepath.Join(repo, "victim.txt"), victimBytes, 0640); err != nil {
		t.Fatal(err)
	}
	runGit(repo, "add", "victim.txt")
	runGit(repo, "commit", "-qm", "init")

	project, err := service.CreateProject(f.ctx, domain.ProjectInput{RootPath: repo, Name: "APFS 删除恢复项目"}, key("apfs delete project"))
	if err != nil {
		t.Fatal(err)
	}
	channel, err := service.CreateChannel(f.ctx, project.ID, domain.ChannelInput{Name: "协作"}, key("apfs delete channel"))
	if err != nil {
		t.Fatal(err)
	}
	f.scope = domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
	member := f.member(t, "卷内删除成员", domain.Permanent)
	task, grant := f.authorizeWrite(t, member, repo)
	attempt, err := service.StartAttempt(f.ctx, f.scope, task.ID, domain.AttemptInput{}, key("start volume delete"))
	if err != nil {
		t.Fatal(err)
	}
	volDir := filepath.Join(data, "worktree-volumes")
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		vol, err := workspacefs.InspectWorktreeVolume(ctx, volDir, attempt.ID)
		if errors.Is(err, os.ErrNotExist) {
			return
		}
		if err == nil && vol.Mount == workspacefs.WorktreeVolumeWriteMount {
			vol, err = workspacefs.SealWorktreeVolume(ctx, volDir, attempt.ID, vol.Generation)
		}
		if err == nil && vol.Mount == workspacefs.WorktreeVolumeReadMount {
			_, err = workspacefs.UnmountWorktreeVolumeReview(ctx, volDir, attempt.ID, vol.Generation)
		}
		if err != nil {
			t.Errorf("cleanup volume: %v", err)
		}
	})

	type runResult struct {
		turnID  domain.ID
		control domain.ProcessIdentity
		err     error
	}
	done := make(chan runResult, 1)
	api := libraryAPI(t, f)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		var res runResult
		defer func() { done <- res }()
		if req.WorktreeVolume == nil {
			return domain.ExecutionReceipt{State: domain.RunNotStarted}, errors.New("expected volume launch")
		}
		boot, err := adapter.LaunchBootID()
		if err != nil {
			res.err = err
			return domain.ExecutionReceipt{}, err
		}
		control, stopControl, err := sleepVolumePeer(ctx, boot)
		if err != nil {
			res.err = err
			return domain.ExecutionReceipt{}, err
		}
		defer stopControl()
		worker, stopWorker, err := sleepVolumePeer(ctx, boot)
		if err != nil {
			res.err = err
			return domain.ExecutionReceipt{}, err
		}
		res.control = control
		if err := emit(domain.ProviderEvent{Process: &control}); err != nil {
			stopWorker()
			res.err = err
			return domain.ExecutionReceipt{}, err
		}
		at := time.Now().UTC()
		lease := &domain.WorktreeVolumeLease{Generation: req.WorktreeVolume.Generation, ScopeHash: req.NativeScope.Fingerprint(), Control: control, Worker: worker}
		if err := emit(domain.ProviderEvent{WorktreeVolumeLease: lease, AcceptedAt: &at, NativeSessionID: "apfs-del"}); err != nil {
			stopWorker()
			res.err = err
			return domain.ExecutionReceipt{}, err
		}
		id, err := service.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			stopWorker()
			res.err = err
			return domain.ExecutionReceipt{}, err
		}
		res.turnID = id.TurnID
		chunk, err := policyMCP[domain.ToolReadWorkspaceFileResult](t, api, req.MCPToken, domain.ToolReadWorkspaceFile,
			domain.ToolReadWorkspaceFileInput{ReadGrantID: grant.ID, Path: "victim.txt"})
		if err != nil {
			stopWorker()
			res.err = err
			return domain.ExecutionReceipt{}, err
		}
		receipts.fail.Store(true)
		if out, err := policyMCP[domain.ToolDeleteWorkspaceFileResult](t, api, req.MCPToken, domain.ToolDeleteWorkspaceFile,
			domain.ToolDeleteWorkspaceFileInput{
				ToolWrite: domain.ToolWrite{IdempotencyKey: "vol-del-loss"}, WriteGrantID: grant.ID, Path: "victim.txt", Revision: chunk.Revision,
			}); !errors.Is(err, domain.Unavailable) || out.OperationID != "" {
			stopWorker()
			res.err = errors.New("expected Unavailable on withheld delete receipt")
			return domain.ExecutionReceipt{}, res.err
		}
		if _, err := os.Lstat(filepath.Join(req.WorktreeVolume.WritableRoot, "victim.txt")); !errors.Is(err, os.ErrNotExist) {
			stopWorker()
			res.err = errors.New("victim still exists inside volume worktree")
			return domain.ExecutionReceipt{}, res.err
		}
		volQuarantine := filepath.Join(filepath.Dir(filepath.Dir(req.WorktreeVolume.WritableRoot)), ".aw-delete-quarantine")
		if qEntries, qErr := os.ReadDir(volQuarantine); qErr != nil || len(qEntries) != 1 {
			stopWorker()
			res.err = errors.New("expected retained quarantine entry on volume root")
			return domain.ExecutionReceipt{}, res.err
		}
		if st := runGit(req.WorktreeVolume.WritableRoot, "status", "--porcelain"); st != "D victim.txt" {
			stopWorker()
			res.err = errors.New("unexpected git status in volume worktree: " + st)
			return domain.ExecutionReceipt{}, res.err
		}
		stopWorker()
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: control, WorktreeVolumeLease: lease}, nil
	}

	if err := service.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	res := <-done
	if res.err != nil {
		t.Fatal(res.err)
	}
	awaitWorkspaceMCPWriteState(t, f, res.turnID, domain.RunUnknown)

	reconcileReq := domain.ReconcileInput{Process: res.control, Mode: domain.ReconcileNoWriteOps}
	_, err = service.ReconcileAttempt(f.ctx, project.ID, attempt.ID, reconcileReq, key("inspect apfs delete"))
	var problem domain.Problem
	if !errors.As(err, &problem) || problem.Code != domain.PreconditionRequired || len(problem.Writes) != 1 || problem.NativeReview == nil {
		t.Fatalf("APFS delete did not expose write + volume review evidence: %+v %v", problem, err)
	}
	proof := problem.Writes[0]
	if proof.EffectsIncomplete || proof.EffectsRevision == "" || proof.ObservedExists || !proof.PreimageExists ||
		proof.PreimageHash != key(string(victimBytes)).PayloadSHA256 {
		t.Fatalf("APFS delete proof mismatch across RO remount: %+v", proof)
	}

	reconcileReq.Mode = domain.ReconcileConfirmedWrite
	reconcileReq.NativeRevision = problem.NativeReview.Revision
	reconcileReq.Confirmations = []domain.ReconcileHash{{
		OperationID: proof.OperationID, PreimageExists: true,
		PreimageHash: proof.PreimageHash, EffectsRevision: proof.EffectsRevision,
	}}
	settled, err := service.ReconcileAttempt(f.ctx, project.ID, attempt.ID, reconcileReq, key("confirm apfs delete"))
	if err != nil || settled.Attempt.State != domain.RunFailedReconciled {
		t.Fatalf("APFS reconcile failed: %+v %v", settled, err)
	}
	if claims := nodeBehaviorClaims(t, f, res.turnID); len(claims) != 0 {
		t.Fatalf("confirmed APFS delete retained claims: %+v", claims)
	}
	settledRun, err := service.AgentRun(f.ctx, res.turnID)
	if err != nil || len(settledRun.Operations) != 1 || settledRun.Operations[0].Outcome != domain.OperationDone {
		t.Fatalf("APFS reconciled op mismatch: %+v %v", settledRun.Operations, err)
	}
}
