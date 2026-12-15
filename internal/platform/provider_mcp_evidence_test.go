package platform_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/platform"
)

func TestProviderMCPRequiresSuccessfulTurn(t *testing.T) {
	p, bound, finish := mcpEvidenceTestProvider(t)
	f, root, shutdown := newProviderStatusService(t, p)
	member := f.member(t, "执行者", domain.Permanent)
	handler := mcpEvidenceHandler(t, f.s)
	assertProviderObservation(t, mcpEvidenceStatus(t, handler), domain.ConnectivityUnchecked, false, false, false, false)

	run := func(message string, state domain.RunState, outcome domain.ModelOutcome, at int64, usage *domain.Usage) {
		t.Helper()
		f.message(t, domain.MessageInput{Content: message, RecipientMemberIDs: []domain.ID{member.ID}}, key(message))
		requestBoundMCPTools(t, handler, nextRun(t, f.p), bound)
		receipt := mcpEvidenceReceipt(state, outcome, at)
		receipt.FirstCallUsage = usage
		finish <- receipt
		got := waitProviderRun(t, f, member.ID, state)
		if got.Receipt == nil || usage != nil && (got.Receipt.FirstCallUsage == nil || *got.Receipt.FirstCallUsage != *usage) {
			t.Fatalf("turn receipt = %+v, want first call usage %+v", got.Receipt, usage)
		}
	}

	run("首次请求", domain.RunFailed, domain.ModelRateLimited, 110, &domain.Usage{InputTokens: 12, CacheReadTokens: 8})
	checkLimited := func(mcp bool, at int64) {
		t.Helper()
		got := mcpEvidenceStatus(t, handler)
		assertProviderObservation(t, got, domain.ConnectivityLimited, true, mcp, false, false)
		if got.ConnectivityEvidence == nil || got.ConnectivityEvidence.Outcome != domain.ModelRateLimited ||
			!got.ConnectivityEvidence.ObservedAt.Equal(time.Unix(at, 0)) {
			t.Errorf("connectivity evidence = %+v, want rate limit at %d", got.ConnectivityEvidence, at)
		}
	}
	checkLimited(false, 110)
	shutdown()
	f.s, _ = openProviderStatusService(t, root, p)
	handler = mcpEvidenceHandler(t, f.s)
	checkLimited(false, 110)

	run("再次请求", domain.RunSucceeded, domain.ModelResponse, 120, nil)
	assertProviderObservation(t, mcpEvidenceStatus(t, handler), domain.ConnectivityAvailable, true, true, false, false)

	run("后续请求", domain.RunFailed, domain.ModelRateLimited, 130, nil)
	checkLimited(true, 130)
	if got := mcpEvidenceStatus(t, handler).CapabilityObservedAt; got == nil || !got.Equal(time.Unix(120, 0)) {
		t.Errorf("capability observed at %v, want successful turn at 120", got)
	}
}

func mcpEvidenceTestProvider(t *testing.T) (*statusTestProvider, <-chan struct{}, chan<- domain.ExecutionReceipt) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	bound, finish := make(chan struct{}, 1), make(chan domain.ExecutionReceipt, 1)
	p := &statusTestProvider{testProvider: &testProvider{runs: make(chan domain.RunRequest, 1)}}
	p.run = func(ctx context.Context, _ domain.RunRequest, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		if err := event(domain.ProviderEvent{Process: &process, Selection: installedProvider.Selection()}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		bound <- struct{}{}
		select {
		case receipt := <-finish:
			return receipt, nil
		case <-ctx.Done():
			return domain.ExecutionReceipt{}, ctx.Err()
		}
	}
	return p, bound, finish
}

func mcpEvidenceReceipt(state domain.RunState, outcome domain.ModelOutcome, at int64) domain.ExecutionReceipt {
	return domain.ExecutionReceipt{State: state, Process: process, Provider: &domain.ProviderRunEvidence{
		Selection: installedProvider.Selection(), Outcome: outcome, Trust: domain.TrustedLocal, ObservedAt: time.Unix(at, 0).UTC(),
	}}
}

func mcpEvidenceHandler(t *testing.T, s *platform.Service) http.Handler {
	t.Helper()
	server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: httpapi.DefaultAddress}, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	return server.Handler
}

func requestBoundMCPTools(t *testing.T, handler http.Handler, req domain.RunRequest, bound <-chan struct{}) {
	t.Helper()
	select {
	case <-bound:
	case <-time.After(4 * time.Second):
		t.Fatal("provider process not bound")
	}
	r := httptest.NewRequest(http.MethodPost, req.MCPURL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	r.Header.Set("Authorization", "Bearer "+req.MCPToken)
	r.Header.Set("MCP-Protocol-Version", domain.MemberMCPVersion)
	r.Header.Set("Accept", "application/json, text/event-stream")
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"name":"list_members"`) {
		t.Fatalf("MCP tools/list = %d %s, want successful member tools response", w.Code, w.Body)
	}
}

func mcpEvidenceStatus(t *testing.T, handler http.Handler) domain.ProviderStatus {
	t.Helper()
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://"+httpapi.DefaultAddress+"/api/v1/providers", nil))
	var statuses []domain.ProviderStatus
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &statuses) != nil || len(statuses) != 1 {
		t.Fatalf("provider statuses = %d %s", w.Code, w.Body)
	}
	got := statuses[0]
	if got.Selection() != installedProvider.Selection() || got.Install != domain.InstallPresent || got.Account != domain.AccountLoggedIn {
		t.Fatalf("provider status = %+v, want logged-in fixture installation", got)
	}
	return got
}
