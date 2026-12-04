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
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

type pinnedVerifierProvider struct {
	*testProvider
	verificationReady *atomic.Bool
}

func (p pinnedVerifierProvider) Probe(ctx context.Context) ([]domain.ProviderStatus, error) {
	out, err := p.testProvider.Probe(ctx)
	out[0].NativeExecution = &domain.NativeExecutionReadiness{Ready: true}
	return out, err
}

func (pinnedVerifierProvider) SupportsNativeExecution(id string) bool { return id == "test" }

func (p pinnedVerifierProvider) SupportsNativeVerification(id string) bool {
	return p.SupportsNativeExecution(id) && p.verificationReady.Load()
}

func (pinnedVerifierProvider) InspectNativeWorker(context.Context, domain.NativeWorkerIdentity) (domain.ProcessState, error) {
	return domain.ProcessAbsent, nil
}

type pinnedVerifierRun struct {
	request  domain.RunRequest
	identity domain.ExecutionIdentity
	err      error
}

func TestNativeVerifierUsesOnlyMatchingTerminalTree(t *testing.T) {
	for _, earlySubmission := range []bool{true, false} {
		t.Run(fmt.Sprintf("early_submission_%t", earlySubmission), func(t *testing.T) {
			testNativeVerifierTree(t, earlySubmission)
		})
	}
}

func testNativeVerifierTree(t *testing.T, earlySubmission bool) {
	f := newFixture(t)
	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s %v", args, out, err)
		}
	}
	runGit("init", "-q", "-b", "master")
	if err := os.WriteFile(filepath.Join(repo, "note.txt"), []byte("base"), 0600); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "initial")
	var verificationReady atomic.Bool
	service, err := platform.New(platform.Config{DataDir: t.TempDir(), MaxActive: 2, MCPURL: "http://127.0.0.1:7310" + domain.MemberMCPPath, MessageRouter: testMessageRouter(fixtureDiscussion)}, f.db,
		pinnedVerifierProvider{testProvider: f.p, verificationReady: &verificationReady})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	f.s = service
	project, err := service.CreateProject(f.ctx, domain.ProjectInput{Name: "代码", RootPath: repo}, key("pinned verifier project"))
	if err != nil {
		t.Fatal(err)
	}
	channel, err := service.CreateChannel(f.ctx, project.ID, domain.ChannelInput{Name: "协作"}, key("pinned verifier channel"))
	if err != nil {
		t.Fatal(err)
	}
	f.scope = domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
	writer := f.member(t, "作者", domain.Permanent)
	verifier := f.member(t, "验证", domain.Permanent)
	task, _ := f.authorizeWrite(t, writer, repo)
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		task.VerificationRequired = true
		return tx.SaveTask(task)
	}); err != nil {
		t.Fatal(err)
	}
	a, err := service.StartAttempt(f.ctx, f.scope, task.ID, domain.AttemptInput{}, key("pinned author"))
	if err != nil {
		t.Fatal(err)
	}
	authorReady, verifierReady := make(chan pinnedVerifierRun, 1), make(chan pinnedVerifierRun, 1)
	authorRelease, verifierRelease := make(chan struct{}), make(chan struct{})
	f.p.run = func(ctx context.Context, req domain.RunRequest, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		pinned := strings.HasSuffix(req.MCPURL, domain.VerifierMCPPath)
		at := time.Now().UTC()
		receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, FinishedAt: &at}
		if err := event(domain.ProviderEvent{Process: &process}); err != nil {
			return receipt, err
		}
		if req.NativeScope == nil {
			if pinned {
				verifierReady <- pinnedVerifierRun{err: errors.New("verification ran without native scope")}
			}
			return receipt, event(domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: "native"})
		}
		lease := domain.NativeWorkerLease{ScopeHash: req.NativeScope.Fingerprint(), Worker: domain.NativeWorkerIdentity{
			PID: 98, BootID: process.BootID, StartedAt: "worker", PIDNamespace: "3", NetworkNamespace: "4", LandlockABI: 6,
		}}
		if err := event(domain.ProviderEvent{NativeWorker: &lease}); err != nil {
			return receipt, err
		}
		if err := event(domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: "native"}); err != nil {
			return receipt, err
		}
		receipt.NativeWorker = &domain.NativeWorkerReceipt{Lease: lease, Drained: true}
		if !pinned {
			identity, err := service.AuthenticateMember(ctx, req.MCPToken)
			if err == nil {
				err = os.WriteFile(filepath.Join(req.CWD, "note.txt"), []byte("submitted frozen source"), 0600)
			}
			authorReady <- pinnedVerifierRun{request: req, identity: identity, err: err}
			select {
			case <-authorRelease:
			case <-ctx.Done():
			}
			return receipt, err
		}
		identity, err := service.AuthenticateVerifier(ctx, req.MCPToken)
		if err == nil {
			err = runPinnedSyntheticVerifier(ctx, service, req, identity, event)
		}
		verifierReady <- pinnedVerifierRun{request: req, identity: identity, err: err}
		select {
		case <-verifierRelease:
		case <-ctx.Done():
		}
		return receipt, err
	}
	if err := service.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	author := receivePinnedVerifierRun(t, authorReady)
	if author.identity.AttemptID != a.ID {
		t.Fatalf("unexpected author attempt: %+v", author.identity)
	}
	input := domain.SubmissionInput{AttemptID: a.ID, Summary: "代码验收"}
	var sub domain.Submission
	if earlySubmission {
		sub, err = service.Submit(f.ctx, f.scope, task.ID, input, key("pinned submit"))
		if err != nil {
			t.Fatal(err)
		}
		_, err = service.RequestVerification(f.ctx, f.scope, task.ID, domain.VerificationRequestInput{
			SubmissionID: sub.ID, VerifierMemberID: verifier.ID,
		}, key("verifier before terminal"))
		if !errors.Is(err, domain.PreconditionFailed) {
			t.Fatalf("verification accepted before author worker exit: %v", err)
		}
	}
	close(authorRelease)
	waitPinnedVerifierState(t, service, author.identity.TurnID)
	if err := os.WriteFile(filepath.Join(author.request.CWD, "note.txt"), []byte("later author mutation"), 0600); err != nil {
		t.Fatal(err)
	}
	if !earlySubmission {
		sub, err = service.Submit(f.ctx, f.scope, task.ID, input, key("pinned submit"))
		if err != nil {
			t.Fatal(err)
		}
	}
	requestVerification := domain.VerificationRequestInput{
		SubmissionID: sub.ID, VerifierMemberID: verifier.ID,
	}
	if _, err := service.RequestVerification(f.ctx, f.scope, task.ID, requestVerification, key("no native verifier evidence")); !errors.Is(err, domain.Unavailable) {
		t.Fatalf("verification accepted from a provider without command receipts: %v", err)
	}
	verificationReady.Store(true)
	if _, err := service.RequestVerification(f.ctx, f.scope, task.ID, requestVerification, key("verification request")); err != nil {
		t.Fatal(err)
	}
	check := receivePinnedVerifierRun(t, verifierReady)
	if check.request.CWD == author.request.CWD || check.request.CWD == repo ||
		!strings.Contains(check.request.CWD, "/verification-trees/") || check.identity.MemberID != verifier.ID {
		t.Fatalf("unexpected verification scope and identity: %+v %+v", check.request.NativeScope, check.identity)
	}
	review := domain.ReviewInput{SubmissionID: sub.ID, Outcome: domain.ReviewAccepted}
	if _, err := service.Review(f.ctx, f.scope, task.ID, review, key("pinned review before verifier terminal")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("human accepted while verifier still active: %v", err)
	}
	close(verifierRelease)
	waitPinnedVerifierState(t, service, check.identity.TurnID)
	if _, err := service.Review(f.ctx, f.scope, task.ID, review, key("pinned review")); err != nil {
		t.Fatal(err)
	}
}

func runPinnedSyntheticVerifier(ctx context.Context, service *platform.Service, req domain.RunRequest,
	id domain.ExecutionIdentity, event func(domain.ProviderEvent) error) error {
	if len(req.NativeScope.Roots) != 1 || req.NativeScope.Roots[0].Writable || req.NativeScope.Roots[0].Path != req.CWD {
		return fmt.Errorf("expected exclusive read-only verification root: %+v", req.NativeScope)
	}
	bytes, err := os.ReadFile(filepath.Join(req.CWD, "note.txt"))
	if err != nil || string(bytes) != "submitted frozen source" {
		return fmt.Errorf("verification read mutable author bytes: %q %v", bytes, err)
	}
	in := domain.ToolRecordVerificationInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "pinned result"},
		Outcome: domain.VerificationPassed, Evidence: "已核验固定版本的代码"}
	call := domain.MemberCall{Name: domain.ToolRecordVerification, Input: in, PayloadSHA256: key("verdict").PayloadSHA256}
	if _, err := service.CallVerifierTool(ctx, id, call); !errors.Is(err, domain.PreconditionFailed) {
		return fmt.Errorf("verdict without command was not refused: %v", err)
	}
	if err := event(domain.ProviderEvent{VerificationCommand: &domain.NativeVerificationCommand{
		ItemID: "command", CommandSHA256: key("test command").PayloadSHA256, ExitCode: 0,
	}}); err != nil {
		return err
	}
	_, err = service.CallVerifierTool(ctx, id, call)
	return err
}

func receivePinnedVerifierRun(t *testing.T, ready <-chan pinnedVerifierRun) pinnedVerifierRun {
	t.Helper()
	select {
	case value := <-ready:
		if value.err != nil {
			t.Fatal(value.err)
		}
		return value
	case <-time.After(12 * time.Second):
		t.Fatal("expected run did not reach its native verifier state")
		return pinnedVerifierRun{}
	}
}

func waitPinnedVerifierState(t *testing.T, service *platform.Service, id domain.ID) {
	t.Helper()
	for deadline := time.Now().Add(12 * time.Second); time.Now().Before(deadline); {
		run, err := service.AgentRun(context.Background(), id)
		if err == nil && run.Turn.State == domain.RunSucceeded {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("native successful terminal state did not settle")
}
