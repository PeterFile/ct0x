package platform_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

func TestNonWorktreeWriteTaskPinnedSnapshotVerifier(t *testing.T) {
	for _, tc := range []struct {
		name            string
		nativeAuthor    bool
		earlySubmission bool
		darwinMode      string
	}{
		{name: "native_author_early", nativeAuthor: true, earlySubmission: true},
		{name: "native_author_post_exit", nativeAuthor: true, earlySubmission: false},
		{name: "mcp_author_early", nativeAuthor: false, earlySubmission: true},
		{name: "mcp_author_post_exit", nativeAuthor: false, earlySubmission: false},
		{name: "darwin_pinned_snapshot", nativeAuthor: false, earlySubmission: true, darwinMode: "succeeded"},
		{name: "darwin_pinned_failed", earlySubmission: true, darwinMode: "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.nativeAuthor && runtime.GOOS != "linux" {
				t.Skip("raw non-volume writable native execution requires Linux baseline inventory")
			}
			testNonWorktreePinnedSnapshotVerifier(t, tc.nativeAuthor, tc.earlySubmission, tc.darwinMode)
		})
	}
}

type nonWorktreeVerifierProvider struct {
	*testProvider
	nativeAuthor      bool
	verificationReady *atomic.Bool
	darwinMode        string
}

func (p nonWorktreeVerifierProvider) Probe(ctx context.Context) ([]domain.ProviderStatus, error) {
	out, err := p.testProvider.Probe(ctx)
	out[0].NativeExecution = &domain.NativeExecutionReadiness{Ready: true}
	return out, err
}

func (p nonWorktreeVerifierProvider) SupportsNativeExecution(id string) bool {
	if !p.nativeAuthor {
		return false
	}
	return id == "test"
}

func (p nonWorktreeVerifierProvider) SupportsNativeVerification(id string) bool {
	return id == "test" && p.verificationReady.Load()
}

func (nonWorktreeVerifierProvider) InspectNativeWorker(context.Context, domain.NativeWorkerIdentity) (domain.ProcessState, error) {
	return domain.ProcessAbsent, nil
}

func (p nonWorktreeVerifierProvider) SupportsDarwinVerification(id string) bool {
	return p.darwinMode != "" && p.SupportsNativeVerification(id)
}

func (p nonWorktreeVerifierProvider) InspectDarwinVerification(context.Context, domain.DarwinVerificationLease) (domain.ProcessState, error) {
	return domain.ProcessAbsent, nil
}

func (nonWorktreeVerifierProvider) CleanupDarwinVerification(context.Context, domain.DarwinVerificationLease) error {
	return nil
}

type nonWorktreeRun struct {
	request  domain.RunRequest
	identity domain.ExecutionIdentity
	err      error
}

func receiveNonWorktreeRun(t *testing.T, ready <-chan nonWorktreeRun) nonWorktreeRun {
	t.Helper()
	select {
	case value := <-ready:
		if value.err != nil {
			t.Fatal(value.err)
		}
		return value
	case <-time.After(12 * time.Second):
		t.Fatal("expected run did not arrive")
		return nonWorktreeRun{}
	}
}

func waitNonWorktreeState(t *testing.T, service *platform.Service, id domain.ID, state domain.RunState) {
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

func testNonWorktreePinnedSnapshotVerifier(t *testing.T, nativeAuthor, earlySubmission bool, darwinMode string) {
	f := newFixture(t)
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "app.txt"), []byte("initial content"), 0600); err != nil {
		t.Fatal(err)
	}

	var verificationReady atomic.Bool
	verificationReady.Store(false)
	scratch := t.TempDir()
	provider := nonWorktreeVerifierProvider{
		testProvider: f.p, nativeAuthor: nativeAuthor, verificationReady: &verificationReady, darwinMode: darwinMode,
	}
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
	verifier := f.member(t, "独立验证", domain.Permanent)
	task, grant := f.authorizeWrite(t, writer, workspace)
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		task.VerificationRequired = true
		return tx.SaveTask(task)
	}); err != nil {
		t.Fatal(err)
	}
	a, err := service.StartAttempt(f.ctx, f.scope, task.ID, domain.AttemptInput{}, key("non-wt attempt"))
	if err != nil {
		t.Fatal(err)
	}
	if a.Worktree != nil {
		t.Fatalf("expected non-worktree attempt, got %+v", a.Worktree)
	}

	api := libraryAPI(t, f)
	authorReady, verifierReady := make(chan nonWorktreeRun, 1), make(chan nonWorktreeRun, 1)
	authorRelease, verifierRelease := make(chan struct{}), make(chan struct{})
	f.p.run = func(ctx context.Context, req domain.RunRequest, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		pinned := strings.HasSuffix(req.MCPURL, domain.VerifierMCPPath)
		at := time.Now().UTC()
		receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, FinishedAt: &at}
		if err := event(domain.ProviderEvent{Process: &process}); err != nil {
			return receipt, err
		}
		if !pinned {
			if nativeAuthor {
				if req.NativeScope == nil {
					return receipt, errors.New("expected native scope for native author")
				}
				lease := domain.NativeWorkerLease{ScopeHash: req.NativeScope.Fingerprint(), Worker: domain.NativeWorkerIdentity{
					PID: 97, BootID: process.BootID, StartedAt: "author", PIDNamespace: "3", NetworkNamespace: "4", LandlockABI: 6,
				}}
				if err := event(domain.ProviderEvent{NativeWorker: &lease}); err != nil {
					return receipt, err
				}
				receipt.NativeWorker = &domain.NativeWorkerReceipt{Lease: lease, Drained: true}
			} else if req.NativeScope != nil {
				return receipt, errors.New("unexpected native scope for MCP-only author")
			}
			if err := event(domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: "author-session"}); err != nil {
				return receipt, err
			}
			identity, err := service.AuthenticateMember(ctx, req.MCPToken)
			if err == nil {
				if nativeAuthor {
					err = os.WriteFile(filepath.Join(workspace, "app.txt"), []byte("frozen non-worktree bytes"), 0600)
				} else {
					_, err = policyMCP[domain.ToolEditWorkspaceFileResult](t, api, req.MCPToken, domain.ToolEditWorkspaceFile, domain.ToolEditWorkspaceFileInput{
						ToolWrite: domain.ToolWrite{IdempotencyKey: "mcp-write-nonwt"}, WriteGrantID: grant.ID, Path: "created.txt", Base64: "ZnJvemVuIG1jcA==",
					})
				}
			}
			authorReady <- nonWorktreeRun{request: req, identity: identity, err: err}
			select {
			case <-authorRelease:
			case <-ctx.Done():
			}
			return receipt, err
		}

		if req.NativeScope == nil {
			verifierReady <- nonWorktreeRun{err: errors.New("verifier ran without native scope")}
			return receipt, errors.New("verifier ran without native scope")
		}
		if req.DarwinVerification != nil {
			if darwinMode == "" {
				return receipt, errors.New("unexpected darwin verification")
			}
			lease := domain.DarwinVerificationLease{Target: *req.DarwinVerification, ScopeHash: req.NativeScope.Fingerprint(), Control: process,
				Worker: domain.ProcessIdentity{PID: 99, PGID: 99, BootID: process.BootID, StartedAt: "darwin-verifier"}, ScratchDir: scratch, ScratchKey: "scratch-key"}
			if err := event(domain.ProviderEvent{DarwinVerification: &lease}); err != nil {
				return receipt, err
			}
			receipt.DarwinVerification = &domain.DarwinVerificationReceipt{Lease: lease}
		} else {
			lease := domain.NativeWorkerLease{ScopeHash: req.NativeScope.Fingerprint(), Worker: domain.NativeWorkerIdentity{
				PID: 98, BootID: process.BootID, StartedAt: "verifier", PIDNamespace: "3", NetworkNamespace: "4", LandlockABI: 6,
			}}
			if err := event(domain.ProviderEvent{NativeWorker: &lease}); err != nil {
				return receipt, err
			}
			receipt.NativeWorker = &domain.NativeWorkerReceipt{Lease: lease, Drained: true}
		}
		if err := event(domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: "verifier-session"}); err != nil {
			return receipt, err
		}
		identity, err := service.AuthenticateVerifier(ctx, req.MCPToken)
		if err == nil {
			if len(req.NativeScope.Roots) != 1 || req.NativeScope.Roots[0].Writable || req.NativeScope.Roots[0].Path != req.CWD {
				err = fmt.Errorf("expected read-only pinned snapshot scope: %+v", req.NativeScope)
			} else {
				wantFile, wantText := "app.txt", "frozen non-worktree bytes"
				if !nativeAuthor {
					wantFile, wantText = "created.txt", "frozen mcp"
				}
				got, readErr := os.ReadFile(filepath.Join(req.CWD, wantFile))
				if readErr != nil || string(got) != wantText {
					err = fmt.Errorf("verifier saw tampered/wrong bytes for %s: %q %v", wantFile, got, readErr)
				}
			}
		}
		if err == nil {
			in := domain.ToolRecordVerificationInput{
				ToolWrite: domain.ToolWrite{IdempotencyKey: "nonwt verdict"},
				Outcome:   domain.VerificationPassed, Evidence: "已核验非工作树目录快照",
			}
			call := domain.MemberCall{Name: domain.ToolRecordVerification, Input: in, PayloadSHA256: key("nonwt verdict").PayloadSHA256}
			if _, callErr := service.CallVerifierTool(ctx, identity, call); !errors.Is(callErr, domain.PreconditionFailed) {
				err = fmt.Errorf("verdict before verification command was allowed: %v", callErr)
			} else if cmdErr := event(domain.ProviderEvent{VerificationCommand: &domain.NativeVerificationCommand{
				ItemID: "cmd-1", CommandSHA256: key("go test ./...").PayloadSHA256, ExitCode: 0,
			}}); cmdErr != nil {
				err = cmdErr
			} else {
				_, err = service.CallVerifierTool(ctx, identity, call)
			}
		}
		if darwinMode == "failed" {
			receipt.State = domain.RunFailed
		}
		verifierReady <- nonWorktreeRun{request: req, identity: identity, err: err}
		select {
		case <-verifierRelease:
		case <-ctx.Done():
		}
		return receipt, err
	}

	if err := service.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	author := receiveNonWorktreeRun(t, authorReady)
	input := domain.SubmissionInput{AttemptID: a.ID, Summary: "非工作树目录交付"}
	var sub domain.Submission
	if earlySubmission {
		sub, err = service.Submit(f.ctx, f.scope, task.ID, input, key("nonwt early submit"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := service.RequestVerification(f.ctx, f.scope, task.ID, domain.VerificationRequestInput{
			SubmissionID: sub.ID, VerifierMemberID: verifier.ID,
		}, key("early verifier rejected")); !errors.Is(err, domain.PreconditionFailed) {
			t.Fatalf("verification accepted before author exit: %v", err)
		}
	}
	close(authorRelease)
	waitNonWorktreeState(t, service, author.identity.TurnID, domain.RunSucceeded)

	if err := os.WriteFile(filepath.Join(workspace, "app.txt"), []byte("live tamper after exit"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "created.txt"), []byte("tampered mcp file"), 0600); err != nil {
		t.Fatal(err)
	}
	if !earlySubmission {
		sub, err = service.Submit(f.ctx, f.scope, task.ID, input, key("nonwt post submit"))
		if err != nil {
			t.Fatal(err)
		}
	}
	reqVer := domain.VerificationRequestInput{SubmissionID: sub.ID, VerifierMemberID: verifier.ID}
	if _, err := service.RequestVerification(f.ctx, f.scope, task.ID, reqVer, key("verifier not ready")); !errors.Is(err, domain.Unavailable) {
		t.Fatalf("verification accepted when verifier lacked native verification readiness: %v", err)
	}
	verificationReady.Store(true)
	if _, err := service.RequestVerification(f.ctx, f.scope, task.ID, reqVer, key("nonwt verify")); err != nil {
		t.Fatal(err)
	}
	check := receiveNonWorktreeRun(t, verifierReady)
	if check.request.CWD == workspace || !strings.Contains(check.request.CWD, "/verification-trees/") {
		t.Fatalf("verifier ran against live workspace instead of materialized snapshot: %s", check.request.CWD)
	}
	pending, err := service.PendingDecisions(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(pending.Items) != 1 || pending.Items[0].Question.SubmissionID != sub.ID {
		t.Fatalf("expected submission decision: %+v %v", pending, err)
	}
	expectReceipt := func(passed bool) {
		t.Helper()
		rows, err := service.SubmissionReceipts(f.ctx, f.scope, []domain.ID{pending.Items[0].SourceMessageID})
		if err != nil || len(rows) != 1 || rows[0].SubmissionID != sub.ID {
			t.Fatalf("expected one receipt for pinned submission: %+v %v", rows, err)
		}
		checks := rows[0].Verifications
		if passed && (len(checks) != 1 || checks[0] != domain.VerificationPassed) ||
			!passed && len(checks) > 0 && (len(checks) != 1 || checks[0] != domain.VerificationPending) {
			t.Errorf("pinned verification passed=%v, got %v", passed, checks)
		}
	}
	expectReceipt(false)
	close(verifierRelease)
	review := domain.ReviewInput{SubmissionID: sub.ID, Outcome: domain.ReviewAccepted}
	if darwinMode == "failed" {
		waitNonWorktreeState(t, service, check.identity.TurnID, domain.RunFailed)
		expectReceipt(false)
		if _, err := service.Review(f.ctx, f.scope, task.ID, review, key("reject failed verifier")); !errors.Is(err, domain.Conflict) {
			t.Fatalf("expected blocked acceptance of failed verifier: %v", err)
		}
		return
	}
	waitNonWorktreeState(t, service, check.identity.TurnID, domain.RunSucceeded)
	expectReceipt(true)
	if _, err := service.Review(f.ctx, f.scope, task.ID, review, key("accept nonwt")); err != nil {
		t.Fatal(err)
	}
	expectReceipt(true)
}

func TestNonWorktreePureTextTaskDoesNotRequireNativeVerifier(t *testing.T) {
	f, task, sub := submitForVerification(t, true, true)
	verifier := f.member(t, "纯文本验证者", domain.Permanent)
	pending, err := f.s.RequestVerification(f.ctx, f.scope, task.ID, domain.VerificationRequestInput{
		SubmissionID: sub.ID, VerifierMemberID: verifier.ID,
	}, key("pure text verify"))
	if err != nil || pending.ID == "" {
		t.Fatalf("pure text verification failed: %+v %v", pending, err)
	}
}

func TestNonWorktreeWorkspaceMutationAndArtifactCannotBypassPinnedSnapshot(t *testing.T) {
	f := newFixture(t)
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "app.txt"), []byte("initial content"), 0600); err != nil {
		t.Fatal(err)
	}

	var verificationReady atomic.Bool
	verificationReady.Store(false)
	scratch := t.TempDir()
	provider := nonWorktreeVerifierProvider{
		testProvider: f.p, nativeAuthor: false, verificationReady: &verificationReady, darwinMode: "succeeded",
	}
	cfg := f.serviceConfig
	cfg.DataDir = t.TempDir()
	service, err := platform.New(cfg, f.db, provider)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	f.s = service

	project, err := service.CreateProject(f.ctx, domain.ProjectInput{Name: "混交项目", RootPath: workspace}, key("mix nonwt project"))
	if err != nil {
		t.Fatal(err)
	}
	channel, err := service.CreateChannel(f.ctx, project.ID, domain.ChannelInput{Name: "协作"}, key("mix nonwt channel"))
	if err != nil {
		t.Fatal(err)
	}
	f.scope = domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
	writer := f.member(t, "作者", domain.Permanent)
	verifier := f.member(t, "独立验证", domain.Permanent)
	task, grant := f.authorizeWrite(t, writer, workspace)
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		task.VerificationRequired = true
		return tx.SaveTask(task)
	}); err != nil {
		t.Fatal(err)
	}
	a, err := service.StartAttempt(f.ctx, f.scope, task.ID, domain.AttemptInput{}, key("mix nonwt attempt"))
	if err != nil {
		t.Fatal(err)
	}

	note := "补充说明文本"
	artifact, err := service.PublishArtifact(f.ctx, f.scope, domain.PublishInput{
		Name: "附带说明", Content: &note, SourceTaskID: task.ID,
	}, key("mix artifact"))
	if err != nil {
		t.Fatal(err)
	}

	api := libraryAPI(t, f)
	authorReady, verifierReady := make(chan nonWorktreeRun, 1), make(chan nonWorktreeRun, 1)
	authorRelease, verifierRelease := make(chan struct{}), make(chan struct{})
	f.p.run = func(ctx context.Context, req domain.RunRequest, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		pinned := strings.HasSuffix(req.MCPURL, domain.VerifierMCPPath)
		at := time.Now().UTC()
		receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, FinishedAt: &at}
		if err := event(domain.ProviderEvent{Process: &process}); err != nil {
			return receipt, err
		}
		if !pinned {
			if err := event(domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: "mix-author"}); err != nil {
				return receipt, err
			}
			identity, err := service.AuthenticateMember(ctx, req.MCPToken)
			if err == nil {
				_, err = policyMCP[domain.ToolEditWorkspaceFileResult](t, api, req.MCPToken, domain.ToolEditWorkspaceFile, domain.ToolEditWorkspaceFileInput{
					ToolWrite: domain.ToolWrite{IdempotencyKey: "mix-mcp-write"}, WriteGrantID: grant.ID, Path: "created.txt", Base64: "ZnJvemVuIG1jcA==",
				})
			}
			authorReady <- nonWorktreeRun{request: req, identity: identity, err: err}
			select {
			case <-authorRelease:
			case <-ctx.Done():
			}
			return receipt, err
		}
		if req.DarwinVerification != nil {
			lease := domain.DarwinVerificationLease{Target: *req.DarwinVerification, ScopeHash: req.NativeScope.Fingerprint(), Control: process,
				Worker: domain.ProcessIdentity{PID: 99, PGID: 99, BootID: process.BootID, StartedAt: "darwin-verifier"}, ScratchDir: scratch, ScratchKey: "scratch-key"}
			if err := event(domain.ProviderEvent{DarwinVerification: &lease}); err != nil {
				return receipt, err
			}
			receipt.DarwinVerification = &domain.DarwinVerificationReceipt{Lease: lease}
		} else {
			lease := domain.NativeWorkerLease{ScopeHash: req.NativeScope.Fingerprint(), Worker: domain.NativeWorkerIdentity{
				PID: 98, BootID: process.BootID, StartedAt: "verifier", PIDNamespace: "3", NetworkNamespace: "4", LandlockABI: 6,
			}}
			if err := event(domain.ProviderEvent{NativeWorker: &lease}); err != nil {
				return receipt, err
			}
			receipt.NativeWorker = &domain.NativeWorkerReceipt{Lease: lease, Drained: true}
		}
		if err := event(domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: "mix-verifier"}); err != nil {
			return receipt, err
		}
		identity, err := service.AuthenticateVerifier(ctx, req.MCPToken)
		if err == nil {
			got, readErr := os.ReadFile(filepath.Join(req.CWD, "created.txt"))
			if readErr != nil || string(got) != "frozen mcp" {
				err = fmt.Errorf("verifier saw wrong created.txt: %q %v", got, readErr)
			} else if _, err = service.CallVerifierTool(ctx, identity, domain.MemberCall{
				Name:  domain.ToolReadArtifact,
				Input: domain.ToolVerifierReadArtifactInput{ArtifactRef: domain.ArtifactRef{ArtifactID: artifact.ArtifactID, VersionID: artifact.ID}},
			}); err == nil {
				if cmdErr := event(domain.ProviderEvent{VerificationCommand: &domain.NativeVerificationCommand{
					ItemID: "cmd-mix", CommandSHA256: key("go test ./...").PayloadSHA256, ExitCode: 0,
				}}); cmdErr != nil {
					err = cmdErr
				} else {
					_, err = service.CallVerifierTool(ctx, identity, domain.MemberCall{
						Name: domain.ToolRecordVerification,
						Input: domain.ToolRecordVerificationInput{
							ToolWrite: domain.ToolWrite{IdempotencyKey: "mix verdict"},
							Outcome:   domain.VerificationPassed, Evidence: "已核验含工作区写入与成果的快照",
						},
						PayloadSHA256: key("mix verdict").PayloadSHA256,
					})
				}
			}
		}
		verifierReady <- nonWorktreeRun{request: req, identity: identity, err: err}
		select {
		case <-verifierRelease:
		case <-ctx.Done():
		}
		return receipt, err
	}
	if err := service.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	author := receiveNonWorktreeRun(t, authorReady)
	sub, err := service.Submit(f.ctx, f.scope, task.ID, domain.SubmissionInput{
		AttemptID: a.ID, Summary: "带工作区写入与成果提交",
		Artifacts: []domain.ArtifactRef{{ArtifactID: artifact.ArtifactID, VersionID: artifact.ID}},
	}, key("mix submit"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.RequestVerification(f.ctx, f.scope, task.ID, domain.VerificationRequestInput{
		SubmissionID: sub.ID, VerifierMemberID: verifier.ID,
	}, key("mix early verify")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("verification bypassed directory snapshot despite workspace mutation: %v", err)
	}
	close(authorRelease)
	waitNonWorktreeState(t, service, author.identity.TurnID, domain.RunSucceeded)
	if err := os.WriteFile(filepath.Join(workspace, "created.txt"), []byte("tampered live bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	verificationReady.Store(true)
	if _, err := service.RequestVerification(f.ctx, f.scope, task.ID, domain.VerificationRequestInput{
		SubmissionID: sub.ID, VerifierMemberID: verifier.ID,
	}, key("mix final verify")); err != nil {
		t.Fatal(err)
	}
	check := receiveNonWorktreeRun(t, verifierReady)
	if check.request.CWD == workspace || !strings.Contains(check.request.CWD, "/verification-trees/") {
		t.Fatalf("verifier ran outside frozen snapshot: %s", check.request.CWD)
	}
	close(verifierRelease)
	waitNonWorktreeState(t, service, check.identity.TurnID, domain.RunSucceeded)
}
