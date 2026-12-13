package platform_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

func TestNativeExecutionScopePinsMatchingTerminalTree(t *testing.T) {
	for _, earlySubmission := range []bool{true, false} {
		t.Run(fmt.Sprintf("early_submission_%t", earlySubmission), func(t *testing.T) {
			testNativeAuthorTree(t, earlySubmission)
		})
	}
}

func testNativeAuthorTree(t *testing.T, earlySubmission bool) {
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
	dataDir := t.TempDir()
	service, err := platform.New(platform.Config{DataDir: dataDir, MaxActive: 2, MCPURL: "http://127.0.0.1:7310" + domain.MemberMCPPath, MessageRouter: testMessageRouter(fixtureDiscussion)}, f.db,
		snapshotAuthorProvider{testProvider: f.p, nativeAuthor: true})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	f.s = service
	project, err := service.CreateProject(f.ctx, domain.ProjectInput{Name: "代码", RootPath: repo}, key("pinned author project"))
	if err != nil {
		t.Fatal(err)
	}
	channel, err := service.CreateChannel(f.ctx, project.ID, domain.ChannelInput{Name: "协作"}, key("pinned author channel"))
	if err != nil {
		t.Fatal(err)
	}
	f.scope = domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
	writer := f.member(t, "作者", domain.Permanent)
	task, _ := f.authorizeWrite(t, writer, repo)
	a, err := service.StartAttempt(f.ctx, f.scope, task.ID, domain.AttemptInput{}, key("pinned author"))
	if err != nil {
		t.Fatal(err)
	}
	authorReady := make(chan snapshotAuthorRun, 1)
	authorRelease := make(chan struct{})
	f.p.run = func(ctx context.Context, req domain.RunRequest, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, FinishedAt: &at}
		if err := event(domain.ProviderEvent{Process: &process}); err != nil {
			return receipt, err
		}
		if req.NativeScope == nil {
			return receipt, event(domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: "native"})
		}
		lease := domain.NativeWorkerLease{ScopeHash: req.NativeScope.Fingerprint(), Worker: domain.NativeWorkerIdentity{
			PID: 98, BootID: process.BootID, StartedAt: "worker", PIDNamespace: "3", NetworkNamespace: "4", LandlockABI: 6,
		}}
		if err := event(domain.ProviderEvent{NativeWorker: &lease}); err != nil {
			return receipt, err
		}
		receipt.NativeWorker = &domain.NativeWorkerReceipt{Lease: lease, Drained: true}
		if err := event(domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: "native"}); err != nil {
			return receipt, err
		}
		identity, err := service.AuthenticateMember(ctx, req.MCPToken)
		if err == nil {
			err = os.WriteFile(filepath.Join(req.CWD, "note.txt"), []byte("submitted frozen source"), 0600)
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
	input := domain.SubmissionInput{AttemptID: a.ID, Summary: "代码验收"}
	var sub domain.Submission
	if earlySubmission {
		sub, err = service.Submit(f.ctx, f.scope, task.ID, input, key("pinned submit"))
		if err != nil {
			t.Fatal(err)
		}
	}
	close(authorRelease)
	waitSnapshotAuthorState(t, service, author.identity.TurnID, domain.RunSucceeded)
	if err := os.WriteFile(filepath.Join(author.request.CWD, "note.txt"), []byte("later author mutation"), 0600); err != nil {
		t.Fatal(err)
	}
	if !earlySubmission {
		sub, err = service.Submit(f.ctx, f.scope, task.ID, input, key("pinned submit"))
		if err != nil {
			t.Fatal(err)
		}
	}
	checkAuthorSnapshot(t, f, dataDir, sub, author.identity.TurnID, "note.txt", "submitted frozen source")
}
