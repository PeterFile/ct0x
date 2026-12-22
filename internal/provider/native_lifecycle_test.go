package provider

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"agentworkspace/internal/domain"
)

func TestNativeSingleUsePreservesWarmChat(t *testing.T) {
	discoveryHome(t)
	p := testRegistry(t, map[string]string{"pi": fixture(t, "pi", "ok"), "codex": fixture(t, "codex", "ok")}, t.TempDir())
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
			if state, err := p.Inspect(ctx, id, chat.Process); err != nil || state != expected {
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
				if state, err := p.Inspect(ctx, id, r.Process); err != nil || state != domain.ProcessAbsent {
					t.Errorf("single-use %q process after completion = %s, %v, want absent", once.SessionID, state, err)
				}
			}
			if state, err := p.Inspect(ctx, id, chat.Process); err != nil || state != expected {
				t.Errorf("chat process after %d single-use turns = %s, %v, want %s", nativeIdleLimit, state, err, expected)
			}
		})
	}
}

func TestPiIdleWindowAndCapacity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPiDriver(nil, "")
		for i := range 9 {
			id := domain.ID(fmt.Sprint(i))
			run := &piRun{}
			p.runMu.Lock()
			p.piRuns[id] = run
			p.keepPi(id, run)
			p.runMu.Unlock()
			time.Sleep(time.Second)
		}
		time.Sleep(4 * time.Minute)
		synctest.Wait()
		p.runMu.Lock()
		remaining, oldest := len(p.piRuns), p.piRuns["0"]
		p.runMu.Unlock()
		if remaining != 8 || oldest != nil {
			t.Fatalf("four minutes after the last turn, expected the eight most recent Pi sessions to remain, got %d", remaining)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		p.runMu.Lock()
		remaining = len(p.piRuns)
		p.runMu.Unlock()
		if remaining != 0 {
			t.Fatalf("Pi sessions retained after five idle minutes: %d", remaining)
		}
	})
}
