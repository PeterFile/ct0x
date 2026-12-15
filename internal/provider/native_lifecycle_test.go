package provider

import (
	"context"
	"fmt"
	"testing"

	"agentworkspace/internal/domain"
)

func TestNativeSingleUsePreservesWarmChat(t *testing.T) {
	discoveryHome(t)
	p := New(fixture(t, "pi", "ok"), fixture(t, "codex", "ok"), t.TempDir())
	t.Cleanup(func() {
		if err := p.Close(); err != nil {
			t.Error(err)
		}
	})

	for _, id := range []string{"pi", "codex"} {
		t.Run(id, func(t *testing.T) {
			ctx := context.Background()
			run := func(req domain.RunRequest) domain.ExecutionReceipt {
				t.Helper()
				var process domain.ProcessIdentity
				r, err := p.Run(ctx, req, func(e domain.ProviderEvent) error {
					if e.Process != nil {
						process = *e.Process
					}
					return nil
				})
				if err != nil || r.State != domain.RunSucceeded || r.AcceptedAt == nil || r.FinishedAt == nil ||
					r.NativeSessionID == "" || r.Process.PID <= 1 || r.Process != process {
					t.Fatalf("session %q receipt = %+v, announced process = %+v, error = %v", req.SessionID, r, process, err)
				}
				return r
			}

			req := domain.RunRequest{ProviderID: id, SessionID: "chat", CWD: t.TempDir(), Prompt: "only new input",
				PromptCacheKey: "chat", MCPURL: fixtureMCPURL, ClaimToken: "chat-claim", MCPToken: "chat-claim"}
			chat := run(req)
			expected := domain.ProcessMatching
			if id == "codex" {
				expected = domain.ProcessAbsent
			}
			if state, err := p.Inspect(ctx, chat.Process); err != nil || state != expected {
				t.Fatalf("chat process after completion = %s, %v, want %s", state, err, expected)
			}

			once := req
			once.SingleUse = true
			endpoints := []string{"http://127.0.0.1:7311" + domain.MemberMCPPath, fixtureMCPURL}
			for i := range nativeIdleLimit {
				once.SessionID = domain.ID(fmt.Sprintf("turn-%d", i))
				once.PromptCacheKey = fmt.Sprintf("wakeup-%d", i)
				once.MCPURL = endpoints[i%len(endpoints)]
				once.ClaimToken = fmt.Sprintf("turn-claim-%d", i)
				once.MCPToken = once.ClaimToken
				r := run(once)
				if state, err := p.Inspect(ctx, r.Process); err != nil || state != domain.ProcessAbsent {
					t.Errorf("single-use %q process after completion = %s, %v, want absent", once.SessionID, state, err)
				}
			}
			if state, err := p.Inspect(ctx, chat.Process); err != nil || state != expected {
				t.Errorf("chat process after %d single-use turns = %s, %v, want %s", nativeIdleLimit, state, err, expected)
			}
		})
	}
}
