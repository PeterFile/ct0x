package platform_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

type failingMCPResponseWriter struct {
	header     http.Header
	status     int
	writeErr   error
	shortWrite bool
	flushErr   error
}

func (w *failingMCPResponseWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *failingMCPResponseWriter) WriteHeader(code int) {
	w.status = code
}

func (w *failingMCPResponseWriter) Write(p []byte) (int, error) {
	if w.writeErr != nil {
		return 0, w.writeErr
	}
	if w.shortWrite && len(p) > 0 {
		return len(p) - 1, nil
	}
	return len(p), nil
}

func (w *failingMCPResponseWriter) FlushError() error {
	return w.flushErr
}

func TestMCPWriteFailureDoesNotPersistMCPCapability(t *testing.T) {
	mcpBodies := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","clientInfo":{"name":"fixture","version":"1"},"capabilities":{}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_members","arguments":{}}}`,
	}
	for _, tc := range []struct {
		name    string
		writer  func() http.ResponseWriter
		wantMCP bool
	}{
		{
			name:    "write_error",
			writer:  func() http.ResponseWriter { return &failingMCPResponseWriter{writeErr: errors.New("broken pipe")} },
			wantMCP: false,
		},
		{
			name:    "short_write",
			writer:  func() http.ResponseWriter { return &failingMCPResponseWriter{shortWrite: true} },
			wantMCP: false,
		},
		{
			name:    "flush_error",
			writer:  func() http.ResponseWriter { return &failingMCPResponseWriter{flushErr: errors.New("connection reset")} },
			wantMCP: false,
		},
		{
			name:    "successful_write",
			writer:  func() http.ResponseWriter { return httptest.NewRecorder() },
			wantMCP: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &statusTestProvider{testProvider: &testProvider{runs: make(chan domain.RunRequest, 1)}}
			var api *http.Server
			p.run = func(_ context.Context, req domain.RunRequest, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
				r := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, Text: "完成", Usage: &domain.Usage{InputTokens: 1}}
				if err := event(domain.ProviderEvent{Process: &process, Selection: installedProvider.Selection()}); err != nil {
					return r, err
				}
				for _, body := range mcpBodies {
					httpReq := httptest.NewRequest(http.MethodPost, "http://"+api.Addr+domain.MemberMCPPath, strings.NewReader(body))
					httpReq.Header.Set("Content-Type", "application/json")
					httpReq.Header.Set("Accept", "application/json, text/event-stream")
					httpReq.Header.Set("Authorization", "Bearer "+req.MCPToken)
					httpReq.Header.Set("MCP-Protocol-Version", domain.MemberMCPVersion)
					api.Handler.ServeHTTP(tc.writer(), httpReq)
				}
				return r, setEvidence(&r, "provider", providerObservation(installedProvider, "model_response", domain.TrustedLocal, 125))
			}
			f, _, _ := newProviderStatusService(t, p)
			api = libraryAPI(t, f)
			member := f.member(t, "执行者", domain.Permanent)
			f.message(t, domain.MessageInput{Content: "核查 MCP 写出证据", RecipientMemberIDs: []domain.ID{member.ID}}, key("mcp-write-"+tc.name))
			waitProviderRun(t, f, member.ID, domain.RunSucceeded)
			got := readProviderStatus(t, f.s)
			assertProviderObservation(t, got, domain.ConnectivityAvailable, true, tc.wantMCP, false, false)
		})
	}
}
