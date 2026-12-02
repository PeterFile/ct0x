package provider

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestGenericAdapterReceipts(t *testing.T) {
	for _, tc := range []struct {
		transport, mode string
		state           domain.RunState
		text            string
		accepted        bool
		wantErr         bool
	}{
		{"acp", "end", domain.RunSucceeded, "hello world", true, false},
		{"acp", "mcp", domain.RunSucceeded, "hello world", true, false},
		{"acp", "permission-denied", domain.RunSucceeded, "hello world", true, false},
		{"acp", "mcp-unsupported", domain.RunNotStarted, "", false, true},
		{"acp", "version", domain.RunNotStarted, "", false, true},
		{"acp", "auth-required", domain.RunNotStarted, "", false, true},
		{"acp", "max_tokens", domain.RunTruncated, "hello world", true, false},
		{"acp", "max_turn_requests", domain.RunTruncated, "hello world", true, false},
		{"acp", "refusal", domain.RunFailed, "hello world", true, false},
		{"acp", "crash", domain.RunUnknown, "", true, true},
		{"acp", "wrong-id", domain.RunUnknown, "", true, true},
		{"acp", "invalid-stop", domain.RunUnknown, "", true, true},
		{"acp", "unclean-exit", domain.RunUnknown, "", true, true},
		{"acp", "timeout", domain.RunUnknown, "", true, true},
		{"non-interactive", "success", domain.RunSucceeded, "reply", true, false},
		{"non-interactive", "failure", domain.RunFailed, "", true, false},
		{"non-interactive", "exit-only", domain.RunUnknown, "", false, true},
		{"non-interactive", "crash", domain.RunUnknown, "", false, true},
		{"non-interactive", "bad-json", domain.RunUnknown, "", false, true},
		{"non-interactive", "wrong-version", domain.RunUnknown, "", false, true},
		{"non-interactive", "duplicate", domain.RunUnknown, "", false, true},
		{"non-interactive", "oversize-tail", domain.RunUnknown, "", false, true},
		{"non-interactive", "artifact-field", domain.RunUnknown, "", false, true},
		{"non-interactive", "exit-conflict", domain.RunUnknown, "", false, true},
		{"non-interactive", "timeout", domain.RunUnknown, "", false, true},
	} {
		t.Run(tc.transport+"/"+tc.mode, func(t *testing.T) {
			p, req := genericFixture(t, tc.transport, tc.mode)
			var process domain.ProcessIdentity
			var accepted bool
			got, err := p.Run(context.Background(), req, func(e domain.ProviderEvent) error {
				if e.Process != nil {
					process = *e.Process
					if _, err := os.Stat(filepath.Join(req.CWD, "started")); !os.IsNotExist(err) {
						t.Error("executable passed the launch gate before the process receipt")
					}
				}
				if e.AcceptedAt != nil {
					if process.PID <= 1 || accepted {
						t.Error("input acceptance must follow process identity exactly once")
					}
					accepted = true
				}
				return nil
			})
			if got.State != tc.state || (err != nil) != tc.wantErr {
				t.Fatalf("state=%s error=%t, want state=%s error=%t", got.State, err != nil, tc.state, tc.wantErr)
			}
			if process.PID <= 1 || got.Process != process || process.PGID != process.PID || process.BootID == "" || process.StartedAt == "" {
				t.Fatal("expected the bound process identity in the run receipt")
			}
			if _, err := os.Stat(filepath.Join(req.CWD, "started")); err != nil {
				t.Fatal("selected test executable was never started")
			}
			terminal := tc.state != domain.RunUnknown && tc.state != domain.RunNotStarted
			if got.Text != tc.text || accepted != tc.accepted || (got.AcceptedAt != nil) != tc.accepted || (got.FinishedAt != nil) != terminal {
				t.Fatal("unexpected text, acceptance, or finish evidence")
			}
			if tc.mode == "timeout" {
				if _, markErr := os.Stat(filepath.Join(req.CWD, "input-received")); markErr != nil || !errors.Is(err, context.DeadlineExceeded) {
					t.Fatal("expected the execution window to expire after sending input")
				}
			}
			if state, err := p.Inspect(context.Background(), got.Process); err != nil || state != domain.ProcessAbsent {
				t.Fatal("fixture process group is still present")
			}
		})
	}
}

func TestGenericAdapterLaunchGate(t *testing.T) {
	for _, transport := range []string{"acp", "non-interactive"} {
		for _, mode := range []string{"reject", "cancel"} {
			t.Run(transport+"/"+mode, func(t *testing.T) {
				p, req := genericFixture(t, transport, "must-not-start")
				bound := false
				want := domain.RunNotStarted
				if mode == "cancel" {
					want = domain.RunAborted
				}
				got, err := p.Run(context.Background(), req, func(e domain.ProviderEvent) error {
					bound = e.Process != nil
					if mode == "cancel" && bound {
						if err := p.Cancel(context.Background(), *e.Process, "old-claim"); !errors.Is(err, domain.PreconditionFailed) {
							t.Error("accepted a stale claim at the launch gate")
						}
						return p.Cancel(context.Background(), *e.Process, req.ClaimToken)
					}
					return domain.PreconditionFailed
				})
				if !bound || got.State != want || (mode == "reject" && !errors.Is(err, domain.PreconditionFailed)) || (mode == "cancel" && err != nil) {
					t.Fatalf("process bound=%t state=%s error=%t, want bound process and state=%s", bound, got.State, err != nil, want)
				}
				if _, err := os.Stat(filepath.Join(req.CWD, "started")); !os.IsNotExist(err) || got.AcceptedAt != nil {
					t.Fatal("rejected launch started the executable or accepted input")
				}
			})
		}
	}
}

func TestGenericAdapterCancellationReceipts(t *testing.T) {
	for _, transport := range []string{"acp", "non-interactive"} {
		for _, mode := range []string{"cancelled", "cancel-lost"} {
			t.Run(transport+"/"+mode, func(t *testing.T) {
				p, req := genericFixture(t, transport, mode)
				ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
				defer cancel()
				bound := make(chan domain.ProcessIdentity, 1)
				type result struct {
					receipt domain.ExecutionReceipt
					err     error
				}
				done := make(chan result, 1)
				go func() {
					receipt, err := p.Run(ctx, req, func(e domain.ProviderEvent) error {
						if e.Process != nil {
							bound <- *e.Process
						}
						return nil
					})
					done <- result{receipt, err}
				}()
				var id domain.ProcessIdentity
				select {
				case id = <-bound:
				case got := <-done:
					t.Fatalf("run returned %s before publishing its process identity", got.receipt.State)
				case <-ctx.Done():
					t.Fatal("timed out waiting for the process identity")
				}
				if !awaitFixture(ctx, req.CWD, "input-received") {
					t.Fatal("fixture did not receive the prompt")
				}
				if err := p.Cancel(ctx, id, "stale-claim"); !errors.Is(err, domain.PreconditionFailed) {
					t.Fatal("cancel accepted a stale claim")
				}
				if err := p.Cancel(ctx, id, req.ClaimToken); err != nil {
					t.Fatal("cancel rejected the active claim")
				}
				if !awaitFixture(ctx, req.CWD, "cancel-received") {
					t.Fatal("fixture did not receive cancellation")
				}
				select {
				case <-done:
					t.Fatal("run returned before the provider could send a terminal response")
				default:
				}
				if err := os.WriteFile(filepath.Join(req.CWD, "release"), nil, 0600); err != nil {
					t.Fatal("could not release cancelled fixture")
				}
				select {
				case got := <-done:
					if mode == "cancelled" {
						if got.err != nil || got.receipt.State != domain.RunAborted || got.receipt.FinishedAt == nil {
							t.Fatal("cancel receipt did not prove termination")
						}
					} else if got.err == nil || got.receipt.State != domain.RunUnknown || got.receipt.FinishedAt != nil {
						t.Fatal("missing cancel receipt did not stay unknown")
					}
				case <-ctx.Done():
					t.Fatal("timed out waiting for the terminal receipt")
				}
			})
		}
	}
}

func TestGenericAdapterRequiresSelectionAndBinding(t *testing.T) {
	_, req := genericFixture(t, "acp", "must-not-start")
	p := New("", "", t.TempDir())
	after := func(domain.ProviderEvent) error {
		t.Error("unregistered provider published a process identity")
		return nil
	}
	got, err := p.Run(context.Background(), req, after)
	if got.State != domain.RunNotStarted || err == nil || got.Process.PID != 0 {
		t.Fatal("an unregistered provider became executable")
	}
	selected, req := genericFixture(t, "acp", "must-not-start")
	got, err = selected.Run(context.Background(), req, nil)
	if got.State != domain.RunNotStarted || !errors.Is(err, domain.Invalid) || got.Process.PID != 0 {
		t.Fatal("selected provider started without a process receipt callback")
	}
}

func TestGenericAdapterRejectsForgedMCPBinding(t *testing.T) {
	for _, field := range []string{"token", "endpoint"} {
		t.Run(field, func(t *testing.T) {
			p, req := genericFixture(t, "acp", "mcp")
			if field == "token" {
				req.MCPToken = "another-execution"
			} else {
				req.MCPURL += "?member_id=another-member"
			}
			got, err := p.Run(context.Background(), req, func(domain.ProviderEvent) error {
				t.Error("invalid binding reached the launch gate")
				return nil
			})
			if got.State != domain.RunNotStarted || !errors.Is(err, domain.Invalid) {
				t.Fatal("expected invalid binding to be rejected before launch")
			}
		})
	}
}
