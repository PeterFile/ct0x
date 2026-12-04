package httpapi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/coordination"
	"agentworkspace/internal/domain"
)

func TestSSEIdleExpiryFinishesHTTPResponse(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle("GET "+eventsPath, events(apiStub{bus: coordination.NewEvents()}))
	mux.Handle("GET "+terminalEventsPath, terminalEvents(idleTerminalStream{}))
	for _, test := range []struct{ name, path, prefix string }{
		{name: "events", path: eventsPath, prefix: ": connected\n\n"},
		{name: "terminal", path: "/api/v1/projects/p/channels/c/terminal-runs/r/events?after=7", prefix: "id: 7\nevent: terminal\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			expiry := make(chan error, 1)
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ctx, cancel := context.WithTimeout(r.Context(), 300*time.Millisecond)
				defer cancel()
				mux.ServeHTTP(shortSSEWriteDeadline{w}, r.WithContext(ctx))
				expiry <- ctx.Err()
			}))
			server.Config.WriteTimeout = restWriteTimeout
			server.Start()
			defer server.Close()

			client := server.Client()
			client.Timeout = 2 * time.Second
			res, err := client.Get(server.URL + test.path)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
				t.Fatalf("unexpected stream response: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
			}
			body, err := io.ReadAll(res.Body)
			if !strings.HasPrefix(string(body), test.prefix) || err != nil {
				t.Fatalf("idle stream did not finish cleanly: body=%q error=%v", body, err)
			}
			if err := <-expiry; err != context.DeadlineExceeded {
				t.Fatalf("stream ended before request expiry: %v", err)
			}
		})
	}
}

type shortSSEWriteDeadline struct{ http.ResponseWriter }

func (w shortSSEWriteDeadline) SetWriteDeadline(deadline time.Time) error {
	if !deadline.IsZero() {
		deadline = time.Now().Add(50 * time.Millisecond)
	}
	return http.NewResponseController(w.ResponseWriter).SetWriteDeadline(deadline)
}

func (w shortSSEWriteDeadline) Unwrap() http.ResponseWriter { return w.ResponseWriter }

type idleTerminalStream struct{ domain.TerminalService }

func (idleTerminalStream) TerminalFrame(_ context.Context, scope domain.Scope, id domain.ID, after uint64) (domain.TerminalFrame, <-chan struct{}, error) {
	if scope != (domain.Scope{ProjectID: "p", ChannelID: "c"}) || id != "r" || after != 7 {
		return domain.TerminalFrame{}, nil, domain.Invalid
	}
	return domain.TerminalFrame{Run: domain.TerminalRun{ID: id, Scope: scope, State: domain.TerminalRunning}, Offset: after, Next: after}, nil, nil
}
