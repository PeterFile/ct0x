package platform_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

type verifierExecution struct {
	request  domain.RunRequest
	receipt  chan domain.ExecutionReceipt
	returned chan struct{}
}

type verifierProviderStub struct {
	testProvider
	status      atomic.Pointer[domain.ProviderStatus]
	failToStart atomic.Bool
	started     chan verifierExecution
}

func (p *verifierProviderStub) Probe(context.Context) ([]domain.ProviderStatus, error) {
	return []domain.ProviderStatus{*p.status.Load()}, nil
}

func (p *verifierProviderStub) Run(ctx context.Context, request domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	if p.failToStart.Load() {
		return domain.ExecutionReceipt{State: domain.RunNotStarted, Reason: "验证运行器未能启动"}, nil
	}
	at := time.Now().UTC()
	if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "verifier-stub"}); err != nil {
		return domain.ExecutionReceipt{State: domain.RunUnknown, Process: process}, err
	}
	receipt := make(chan domain.ExecutionReceipt, 1)
	returned := make(chan struct{})
	defer close(returned)
	p.started <- verifierExecution{request: request, receipt: receipt, returned: returned}
	select {
	case result := <-receipt:
		return result, nil
	case <-ctx.Done():
		return domain.ExecutionReceipt{State: domain.RunUnknown, Process: process}, ctx.Err()
	}
}

type verifierRuntimeFixture struct {
	collaborationFixture
	submission domain.Submission
	provider   *verifierProviderStub
	config     platform.Config
	dbPath     string
}

func newVerifierRuntimeFixture(t *testing.T) *verifierRuntimeFixture {
	t.Helper()
	f, task, submission := submitForVerification(t, true, true)
	child := f.member(t, "独立验证成员", domain.Permanent)
	project, err := f.s.Project(f.ctx, f.scope.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	out := &verifierRuntimeFixture{
		collaborationFixture: collaborationFixture{fixture: f, task: task, child: child},
		submission:           submission,
		provider:             &verifierProviderStub{started: make(chan verifierExecution, 4)},
		config:               platform.Config{DataDir: filepath.Join(project.RootPath, "data"), MaxActive: 2, MCPURL: "http://127.0.0.1:7310" + domain.MemberMCPPath},
		dbPath:               filepath.Join(project.RootPath, "workspace.db"),
	}
	statuses, err := f.p.Probe(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	out.provider.status.Store(&statuses[0])
	out.open(t)
	return out
}

func (f *verifierRuntimeFixture) open(t *testing.T) {
	t.Helper()
	db, err := store.Open(f.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	s, err := platform.New(f.config, db, f.provider)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	f.db, f.s = db, s
	f.server, err = httpapi.NewServerWithConfig(httpapi.Config{Address: httpapi.DefaultAddress, UserVersion: 100}, s, nil)
	if err != nil {
		t.Fatal(err)
	}
}

func (f *verifierRuntimeFixture) reprobe(t *testing.T, account domain.AccountState, route bool) {
	t.Helper()
	status := *f.provider.status.Load()
	status.Account, status.MCPToolRoute = account, route
	f.provider.status.Store(&status)
	response[[]domain.ProviderStatus](t, f.request("POST", "/api/v1/providers/reprobe", "", "reprobe", ""), http.StatusOK)
}

func (f *verifierRuntimeFixture) verificationRequest(key string) *httptest.ResponseRecorder {
	body := fmt.Sprintf(`{"submission_id":%q,"verifier_member_id":%q}`, f.submission.ID, f.child.ID)
	return f.request("POST", f.path()+"/verification-requests", body, key, "")
}

func (f *verifierRuntimeFixture) start(t *testing.T) {
	t.Helper()
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
}

func (f *verifierRuntimeFixture) nextVerification(t *testing.T) (verifierExecution, domain.ExecutionIdentity) {
	t.Helper()
	select {
	case run := <-f.provider.started:
		identity, err := f.s.AuthenticateVerifier(f.ctx, run.request.MCPToken)
		if err != nil {
			t.Fatal(err)
		}
		if identity.MemberID != f.child.ID || identity.TaskID != f.task.ID || !run.request.SingleUse ||
			!strings.HasSuffix(run.request.MCPURL, verifierMCP) || run.request.SessionID != identity.TurnID {
			t.Fatalf("invalid verifier execution: %+v %+v", run.request, identity)
		}
		return run, identity
	case <-time.After(4 * time.Second):
		t.Fatal("verifier did not start")
		return verifierExecution{}, domain.ExecutionIdentity{}
	}
}

func TestVerificationAvailabilityTracksAccountAndMCPRoute(t *testing.T) {
	f := newVerifierRuntimeFixture(t)
	list := func() []domain.Member {
		return response[domain.Page[domain.Member]](t, f.request("GET", f.path()+"/verification-candidates?submission_id="+string(f.submission.ID), "", "", ""), http.StatusOK).Items
	}
	f.reprobe(t, domain.AccountLoggedOut, true)
	if got := list(); len(got) != 0 {
		t.Errorf("logged-out Provider with MCP route returned %d verifier candidates, want none", len(got))
	}
	f.reprobe(t, domain.AccountUnknown, true)
	if got := list(); len(got) != 0 {
		t.Errorf("unverified Provider account returned %d verifier candidates, want none", len(got))
	}
	f.reprobe(t, domain.AccountLoggedIn, false)
	if got := list(); len(got) != 0 {
		t.Errorf("logged-in Provider without MCP route returned %d verifier candidates, want none", len(got))
	}
	response[any](t, f.verificationRequest("no-tool-route"), http.StatusForbidden)
	f.reprobe(t, domain.AccountLoggedIn, true)
	if got := list(); len(got) != 1 || got[0].ID != f.child.ID {
		t.Fatalf("eligible candidate list = %+v", got)
	}
	f.reprobe(t, domain.AccountLoggedOut, true)
	rejected := f.verificationRequest("stale-selection")
	if rejected.Code != http.StatusForbidden {
		t.Errorf("candidate selected before logout returned HTTP %d %s, want 403", rejected.Code, rejected.Body.String())
	}
	checks := response[domain.Page[domain.Verification]](t, f.request("GET", f.path()+"/verifications", "", "", ""), http.StatusOK)
	if len(checks.Items) != 0 {
		t.Fatalf("ineligible verification left %d records", len(checks.Items))
	}
	scope := domain.Scope{ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID, ThreadID: f.task.ThreadID}
	history, err := f.s.History(f.ctx, scope, domain.HistoryQuery{Text: "安排独立验证"})
	if err != nil || len(history.Items) != 0 {
		t.Fatalf("ineligible verification published %d notices: %v", len(history.Items), err)
	}
	f.reprobe(t, domain.AccountNotRequired, true)
	if got := list(); len(got) != 1 || got[0].ID != f.child.ID {
		t.Fatalf("account-free candidate list = %+v", got)
	}
	queued := response[domain.Verification](t, f.verificationRequest("stale-selection"), http.StatusCreated)
	if queued.Outcome != domain.VerificationPending || queued.SubmissionID != f.submission.ID {
		t.Fatalf("queued request = %+v", queued)
	}
	f.reprobe(t, domain.AccountLoggedOut, true)
	f.start(t)
	if runs, err := f.s.AgentRuns(f.ctx, scope, f.child.ID, domain.PageQuery{}); err != nil || len(runs.Items) != 0 {
		t.Fatalf("verifier ran while logged out: %+v %v", runs.Items, err)
	}
	f.reprobe(t, domain.AccountNotRequired, true)
	run, identity := f.nextVerification(t)
	result := toolResponse[domain.Verification](t, f.tool(taskRun{request: run.request}, verifierMCP, "record_verification",
		`{"idempotency_key":"logged-in-check","outcome":"passed","evidence":"固定提交与验收要求一致"}`))
	if result.RequestID != queued.ID || result.TurnID != identity.TurnID {
		t.Fatalf("result cannot be traced to scheduled request: %+v", result)
	}
	run.receipt <- domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process}
	waitFor(t, func() bool {
		got, err := f.s.AgentRun(f.ctx, identity.TurnID)
		return err == nil && got.State == domain.RunSucceeded
	})
}

func TestVerifierRecordIdempotencyConflictPrecedesBusinessValidation(t *testing.T) {
	f := newVerifierRuntimeFixture(t)
	f.reprobe(t, domain.AccountLoggedIn, true)
	f.start(t)
	response[domain.Verification](t, f.verificationRequest("verify-idempotency"), http.StatusCreated)
	run, identity := f.nextVerification(t)
	defer func() {
		run.receipt <- domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process}
		waitFor(t, func() bool {
			got, err := f.s.AgentRun(f.ctx, identity.TurnID)
			return err == nil && got.State == domain.RunSucceeded
		})
	}()
	tr := taskRun{request: run.request}
	origArgs := `{"idempotency_key":"v-key-1","outcome":"passed","evidence":"有效验证证据"}`
	first := toolResponse[domain.Verification](t, f.tool(tr, verifierMCP, "record_verification", origArgs))

	oversized := strings.Repeat("a", 8193)
	conflictResp := f.tool(tr, verifierMCP, "record_verification",
		`{"idempotency_key":"v-key-1","outcome":"passed","evidence":"`+oversized+`"}`)
	if conflictResp.Code != http.StatusOK || !strings.Contains(conflictResp.Body.String(), `"isError":true`) ||
		!strings.Contains(conflictResp.Body.String(), `"conflict"`) || strings.Contains(conflictResp.Body.String(), `-32602`) {
		t.Fatalf("same key with oversized evidence must report conflict, got %d %s", conflictResp.Code, conflictResp.Body.String())
	}

	freshInvalid := f.tool(tr, verifierMCP, "record_verification",
		`{"idempotency_key":"v-key-2","outcome":"passed","evidence":"`+oversized+`"}`)
	if freshInvalid.Code != http.StatusOK || !strings.Contains(freshInvalid.Body.String(), `-32602`) {
		t.Fatalf("fresh key with oversized evidence must report -32602, got %d %s", freshInvalid.Code, freshInvalid.Body.String())
	}

	replayed := toolResponse[domain.Verification](t, f.tool(tr, verifierMCP, "record_verification", origArgs))
	if replayed.ID != first.ID {
		t.Fatalf("replay returned %+v, want %+v", replayed, first)
	}
}
