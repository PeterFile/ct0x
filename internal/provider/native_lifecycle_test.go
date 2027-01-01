package provider

import (
	"context"
	"errors"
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

func TestSessionIdleWindowAndCapacity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newSessionPool[struct{}]()
		for i := range 9 {
			id := domain.ID(fmt.Sprint(i))
			turn, err := p.acquire(t.Context(), domain.ProviderSelection{}, nil, domain.RunRequest{SessionID: id, CWD: t.TempDir()}, nil, false)
			if err != nil {
				t.Fatal(err)
			}
			p.release(turn, true)
			time.Sleep(time.Second)
		}
		time.Sleep(4 * time.Minute)
		synctest.Wait()
		p.runMu.Lock()
		remaining, oldest := len(p.sessions), p.sessions["0"]
		p.runMu.Unlock()
		if remaining != 8 || oldest != nil {
			t.Fatalf("four minutes after the last turn, expected the eight most recent sessions to remain, got %d", remaining)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		p.runMu.Lock()
		remaining = len(p.sessions)
		p.runMu.Unlock()
		if remaining != 0 {
			t.Fatalf("sessions retained after five idle minutes: %d", remaining)
		}
	})
}

func TestParkedSessionAuthority(t *testing.T) {
	requireBoundaryOrSkip(t)
	for _, id := range []string{"pi", "codex"} {
		t.Run(id, func(t *testing.T) {
			discoveryHome(t)
			root, work := t.TempDir(), t.TempDir()
			registry := testRegistry(t, map[string]string{id: fixture(t, id, "ok")}, root)
			status, err := registry.ProbeProvider(t.Context(), id)
			if err != nil || !status.Selection().Bound() {
				t.Fatal(status.Evidence, err)
			}
			req := domain.RunRequest{SessionID: "chat", ProviderID: id, CWD: work, Trust: domain.TrustedLocal, Prompt: "only new input", ClaimToken: "claim-a",
				Boundary: &domain.RunBoundary{DataDir: root, ProjectWorkDir: work}}
			run := func() domain.ExecutionReceipt {
				t.Helper()
				var announced domain.ProcessIdentity
				r, err := registry.Run(t.Context(), req, func(e domain.ProviderEvent) error {
					if e.Process != nil {
						if announced.PID != 0 || e.Selection != status.Selection() {
							return domain.Invalid
						}
						announced = *e.Process
					}
					return nil
				})
				if err != nil || r.State != domain.RunSucceeded || r.Process != announced || r.Text != "答复" || r.AcceptedAt == nil || r.FinishedAt == nil {
					t.Fatalf("turn %s: %+v, %v", req.ClaimToken, r, err)
				}
				return r
			}
			first := run()
			discard := registry.ParkedSession(req, first)
			if discard == nil {
				t.Fatal("successful turn missing parked process evidence")
			}
			if err := registry.Cancel(t.Context(), id, first.Process, req.ClaimToken); !errors.Is(err, domain.PreconditionFailed) {
				t.Fatal("idle claim cancelled worker", err)
			}
			req.NativeSessionID = first.NativeSessionID
			req.ClaimToken = "claim-b"
			if registry.ParkedSession(req, first) != nil {
				t.Fatal("old receipt authenticated a new claim")
			}
			second := run()
			if second.Process != first.Process || second.NativeSessionID != first.NativeSessionID || second.Usage == nil || second.Usage.InputTokens != 100 {
				t.Fatal("continuation lost process, native session or turn usage")
			}
			discard()
			if registry.ParkedSession(req, second) == nil {
				t.Fatal("old cleanup removed the new claim")
			}
			req.ClaimToken = "claim-c"
			req.SystemPrompt = "changed permissions"
			third := run()
			if third.Process == second.Process {
				t.Fatal("changed instructions reused worker")
			}
			if state, err := registry.Inspect(t.Context(), id, second.Process); err != nil || state != domain.ProcessAbsent {
				t.Fatal("previous process still present", state, err)
			}
			fail := registry.ParkedSession(req, third)
			if fail == nil {
				t.Fatal("missing retained process")
			}
			fail()
			fail()
			if state, err := registry.Inspect(t.Context(), id, third.Process); err != nil || state != domain.ProcessAbsent {
				t.Fatal("failed delivery kept process alive", state, err)
			}
			req.ClaimToken, req.SingleUse = "claim-d", true
			once := run()
			if state, err := registry.Inspect(t.Context(), id, once.Process); err != nil || state != domain.ProcessAbsent || registry.ParkedSession(req, once) != nil {
				t.Fatal("single use process retained", state, err)
			}
		})
	}
}
