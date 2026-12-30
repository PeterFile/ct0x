package httpapi

import (
	"context"
	"net/http"
	"testing"

	"agentworkspace/internal/domain"
)

type browserAPI struct {
	apiStub
	calls int
}

func (s *browserAPI) BrowserDevice(context.Context, domain.BrowserControl) (domain.BrowserState, error) {
	s.calls++
	return domain.BrowserState{Running: true}, nil
}

func (s *browserAPI) SendBrowserMessage(_ context.Context, _ domain.ID, _ domain.BrowserMessage, m domain.Mutation) (domain.MessageResult, error) {
	s.calls++
	if m.Key == "" || len(m.PayloadSHA256) != 64 {
		return domain.MessageResult{}, domain.Invalid
	}
	return domain.MessageResult{}, nil
}

func TestBrowserRoutesRequireLocalPrompt(t *testing.T) {
	s := &browserAPI{}
	server := serverFor(t, s, DefaultAddress)
	for _, tc := range []struct {
		path, body string
		code       int
	}{
		{"/api/v1/me/browser-device", `{"action":"start"}`, 200},
		{"/api/v1/direct-chats/chat/browser-messages", `{"bot_id":"a","content":"核对","target":"test"}`, 201},
	} {
		for _, header := range []http.Header{
			nil, {"Origin": {"https://invalid.test"}},
			{"Origin": {"http://" + DefaultAddress}, "X-Forwarded-For": {"127.0.0.1"}},
			{"Origin": {"http://" + DefaultAddress}, "Forwarded": {"host=local"}},
			{"Origin": {"http://" + DefaultAddress}, "Authorization": {"synthetic"}},
		} {
			before := s.calls
			w := callHTTP(t, server, http.MethodPost, tc.path, tc.body, header)
			if w.Code != http.StatusForbidden || before != s.calls {
				t.Fatalf("non-local request reached %s: %d", tc.path, w.Code)
			}
		}
		headers := http.Header{"Origin": {"http://" + DefaultAddress}, "Idempotency-Key": {"local-request"}}
		before := s.calls
		w := callHTTP(t, server, http.MethodPost, tc.path, tc.body, headers)
		if w.Code != tc.code || s.calls != before+1 {
			t.Fatalf("local request to %s: %d", tc.path, w.Code)
		}
		for _, extra := range []string{"url", "script", "profile", "selection", "approved"} {
			w = callHTTP(t, server, http.MethodPost, tc.path, tc.body[:len(tc.body)-1]+",\""+extra+"\":true}", headers)
			if w.Code != http.StatusBadRequest || s.calls != before+1 {
				t.Fatalf("accepted %s", extra)
			}
		}
	}
}
