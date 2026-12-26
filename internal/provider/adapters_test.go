package provider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestACPFrameEnvelope(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		wantErr   error
	}{
		{"result", `{"jsonrpc":"2.0","id":3,"result":{"stopReason":"end_turn"}}`, nil},
		{"error", `{"jsonrpc":"2.0","id":3,"error":{"code":-32000,"message":"fixture"}}`, nil},
		{"request", `{"jsonrpc":"2.0","id":"permission-1","method":"session/request_permission","params":{}}`, nil},
		{"notification", `{"jsonrpc":"2.0","method":"session/update","params":{}}`, nil},
		{"escaped-result", `{"jsonrpc":"2.0","id":3,"resul\u0074":{"stopReason":"end_turn"}}`, nil},
		{"case-jsonrpc", `{"JSONRPC":"2.0","id":3,"result":{}}`, domain.Unavailable},
		{"case-id", `{"jsonrpc":"2.0","ID":3,"result":{}}`, domain.Unavailable},
		{"case-method", `{"jsonrpc":"2.0","METHOD":"session/update","params":{}}`, domain.Unavailable},
		{"case-params", `{"jsonrpc":"2.0","method":"session/update","PARAMS":{}}`, domain.Unavailable},
		{"case-result", `{"jsonrpc":"2.0","id":3,"RESULT":{}}`, domain.Unavailable},
		{"case-error", `{"jsonrpc":"2.0","id":3,"ERROR":{"code":-32000,"message":"fixture"}}`, domain.Unavailable},
		{"duplicate-result", `{"jsonrpc":"2.0","id":3,"result":{"stopReason":"refusal"},"result":{"stopReason":"end_turn"}}`, domain.Unavailable},
		{"duplicate-id-alias", `{"jsonrpc":"2.0","id":2,"I\u0044":3,"result":{"stopReason":"end_turn"}}`, domain.Unavailable},
		{"duplicate-error", `{"jsonrpc":"2.0","id":3,"error":null,"error":{"code":-32000,"message":"fixture"}}`, domain.Unavailable},
		{"duplicate-jsonrpc", `{"jsonrpc":"1.0","jsonrpc":"2.0","id":3,"result":{"stopReason":"end_turn"}}`, domain.Unavailable},
		{"duplicate-method", `{"jsonrpc":"2.0","method":"session/request_permission","Method":"session/update","params":{}}`, domain.Unavailable},
		{"duplicate-params", `{"jsonrpc":"2.0","method":"session/update","params":null,"params":{}}`, domain.Unavailable},
		{"result-and-error", `{"jsonrpc":"2.0","id":3,"result":{"stopReason":"end_turn"},"error":{"code":-32000,"message":"fixture"}}`, domain.Unavailable},
		{"result-and-null-error", `{"jsonrpc":"2.0","id":3,"result":{"stopReason":"end_turn"},"error":null}`, domain.Unavailable},
		{"method-and-result", `{"jsonrpc":"2.0","id":3,"method":"session/update","result":{}}`, domain.Unavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := decodeACPFrame(json.RawMessage(tc.raw)); !errors.Is(err, tc.wantErr) {
				t.Fatalf("decodeACPFrame error=%v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestGenericAdapterReceipts(t *testing.T) {
	for _, tc := range []struct {
		transport, mode string
		state           domain.RunState
		text            string
		accepted        bool
		wantErr         bool
	}{
		{"acp", "end", domain.RunSucceeded, "hello world", true, false},
		{"acp", "tool-progress", domain.RunSucceeded, "hello world", true, false},
		{"acp", "tool-progress-only", domain.RunSucceeded, "", true, false},
		{"acp", "tool-progress-invalid-terminal", domain.RunUnknown, "", false, true},
		{"acp", "malformed-message-content", domain.RunUnknown, "", false, true},
		{"acp", "malformed-message-text", domain.RunUnknown, "", false, true},
		{"acp", "malformed-message-missing-content", domain.RunUnknown, "", true, true},
		{"acp", "malformed-message-null-content", domain.RunUnknown, "", true, true},
		{"acp", "malformed-message-missing-type", domain.RunUnknown, "", true, true},
		{"acp", "mcp", domain.RunSucceeded, "hello world", true, false},
		{"acp", "permission-denied", domain.RunFailed, "hello world", true, false},
		{"acp", "mcp-unsupported", domain.RunNotStarted, "", false, true},
		{"acp", "version", domain.RunNotStarted, "", false, true},
		{"acp", "auth-required", domain.RunNotStarted, "", false, true},
		{"acp", "case-protocol-version", domain.RunUnknown, "", false, true},
		{"acp", "case-mcp-http", domain.RunUnknown, "", false, true},
		{"acp", "case-error-code", domain.RunUnknown, "", false, true},
		{"acp", "case-session-id", domain.RunUnknown, "", false, true},
		{"acp", "case-update-session", domain.RunUnknown, "", false, true},
		{"acp", "case-update-kind", domain.RunUnknown, "", false, true},
		{"acp", "case-update-text", domain.RunUnknown, "", false, true},
		{"acp", "max_tokens", domain.RunTruncated, "hello world", true, false},
		{"acp", "max_turn_requests", domain.RunTruncated, "hello world", true, false},
		{"acp", "refusal", domain.RunFailed, "hello world", true, false},
		{"acp", "case-envelope", domain.RunUnknown, "", true, true},
		{"acp", "case-stop-reason", domain.RunUnknown, "", true, true},
		{"acp", "case-stop-reason-without-text", domain.RunUnknown, "", false, true},
		{"acp", "duplicate-stop-reason-alias", domain.RunUnknown, "", true, true},
		{"acp", "duplicate-stop-reason", domain.RunUnknown, "", true, true},
		{"acp", "duplicate-result", domain.RunUnknown, "", true, true},
		{"acp", "extensions", domain.RunSucceeded, "hello world", true, false},
		{"acp", "unsolicited-cancelled", domain.RunUnknown, "", true, true},
		{"acp", "trailing-update", domain.RunSucceeded, "hello world after stop", true, false},
		{"acp", "trailing-missing-message-content", domain.RunUnknown, "", true, true},
		{"acp", "trailing-conflict", domain.RunUnknown, "", true, true},
		{"acp", "trailing-error", domain.RunUnknown, "", true, true},
		{"acp", "trailing-malformed", domain.RunUnknown, "", true, true},
		{"acp", "trailing-oversize", domain.RunUnknown, "", true, true},
		{"acp", "crash", domain.RunUnknown, "", true, true},
		{"acp", "wrong-id", domain.RunUnknown, "", true, true},
		{"acp", "invalid-stop", domain.RunUnknown, "", true, true},
		{"acp", "unclean-exit", domain.RunUnknown, "", true, true},
		{"acp", "timeout", domain.RunUnknown, "", true, true},
		{"non-interactive", "success", domain.RunSucceeded, "reply", true, false},
		{"non-interactive", "failure", domain.RunFailed, "", true, false},
		{"non-interactive", "escaped-status", domain.RunSucceeded, "reply", true, false},
		{"non-interactive", "null-text", domain.RunSucceeded, "", true, false},
		{"non-interactive", "exit-only", domain.RunUnknown, "", false, true},
		{"non-interactive", "crash", domain.RunUnknown, "", false, true},
		{"non-interactive", "bad-json", domain.RunUnknown, "", false, true},
		{"non-interactive", "wrong-version", domain.RunUnknown, "", false, true},
		{"non-interactive", "uppercase-status", domain.RunUnknown, "", false, true},
		{"non-interactive", "mixed-case-version", domain.RunUnknown, "", false, true},
		{"non-interactive", "uppercase-text", domain.RunUnknown, "", false, true},
		{"non-interactive", "missing-version", domain.RunUnknown, "", false, true},
		{"non-interactive", "missing-status", domain.RunUnknown, "", false, true},
		{"non-interactive", "null-version", domain.RunUnknown, "", false, true},
		{"non-interactive", "null-status", domain.RunUnknown, "", false, true},
		{"non-interactive", "string-version", domain.RunUnknown, "", false, true},
		{"non-interactive", "numeric-text", domain.RunUnknown, "", false, true},
		{"non-interactive", "duplicate", domain.RunUnknown, "", false, true},
		{"non-interactive", "duplicate-same-line", domain.RunUnknown, "", false, true},
		{"non-interactive", "duplicate-status", domain.RunUnknown, "", false, true},
		{"non-interactive", "duplicate-status-alias", domain.RunUnknown, "", false, true},
		{"non-interactive", "duplicate-escaped-status", domain.RunUnknown, "", false, true},
		{"non-interactive", "duplicate-version", domain.RunUnknown, "", false, true},
		{"non-interactive", "duplicate-text", domain.RunUnknown, "", false, true},
		{"non-interactive", "oversize-tail", domain.RunUnknown, "", false, true},
		{"non-interactive", "artifact-field", domain.RunUnknown, "", false, true},
		{"non-interactive", "exit-conflict", domain.RunUnknown, "", false, true},
		{"non-interactive", "timeout", domain.RunUnknown, "", false, true},
	} {
		t.Run(tc.transport+"/"+tc.mode, func(t *testing.T) {
			p, req := genericFixture(t, tc.transport, tc.mode)
			req.PromptCacheKey = fixturePromptCacheKey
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
			switch tc.mode {
			case "duplicate-stop-reason", "duplicate-stop-reason-alias", "duplicate-result", "case-envelope", "case-stop-reason", "case-stop-reason-without-text", "extensions", "unsolicited-cancelled", "tool-progress-invalid-terminal",
				"malformed-message-missing-content", "malformed-message-null-content", "malformed-message-missing-type", "trailing-missing-message-content":
				if _, err := os.Stat(filepath.Join(req.CWD, "prompt-result-written")); err != nil {
					t.Fatal("fixture did not write its prompt result and receive EOF")
				}
			}
			if strings.HasPrefix(tc.mode, "trailing-") {
				if _, err := os.Stat(filepath.Join(req.CWD, "trailing-frames-written")); err != nil {
					t.Fatal("fixture did not write its trailing frames after stdin closed")
				}
			}
			if got.State != tc.state || (err != nil) != tc.wantErr || (got.Provider != nil && got.Provider.PromptCacheKeyApplied != nil) {
				t.Fatalf("state=%s text=%q accepted=%t finished=%t error=%v, want state=%s error=%t", got.State, got.Text, got.AcceptedAt != nil, got.FinishedAt != nil, err, tc.state, tc.wantErr)
			}
			if strings.HasPrefix(tc.mode, "tool-progress") && tc.state == domain.RunSucceeded {
				var outcome domain.ModelOutcome
				if tc.text != "" {
					outcome = domain.ModelResponse
				}
				if got.Provider == nil || !got.Provider.Selection.Bound() || got.Provider.Outcome != outcome {
					t.Errorf("provider evidence=%+v, want bound selection and outcome=%q", got.Provider, outcome)
				}
			} else if got.Provider != nil {
				t.Errorf("unexpected provider evidence: %+v", got.Provider)
			}
			if process.PID <= 1 || got.Process != process || process.PGID != process.PID || process.BootID == "" || process.StartedAt == "" {
				t.Fatal("expected the bound process identity in the run receipt")
			}
			if _, err := os.Stat(filepath.Join(req.CWD, "started")); err != nil {
				t.Fatal("selected test executable was never started")
			}
			terminal := tc.state != domain.RunUnknown && tc.state != domain.RunNotStarted
			if got.Text != tc.text || accepted != tc.accepted || (got.AcceptedAt != nil) != tc.accepted || (got.FinishedAt != nil) != terminal {
				t.Fatalf("text=%q accepted=%t finished=%t, want text=%q accepted=%t finished=%t", got.Text, accepted, got.FinishedAt != nil, tc.text, tc.accepted, terminal)
			}
			if tc.mode == "crash" && got.Interruption != domain.RunDriverDisconnected {
				t.Fatalf("unexpected driver exit not identified: %+v", got)
			}
			if tc.mode == "timeout" {
				if tc.transport == "acp" && got.Interruption != domain.RunIdleTimeout || tc.transport == "non-interactive" && got.Interruption != domain.RunReceiptTimeout {
					t.Fatalf("incorrect stalled adapter reason: %+v", got)
				}
				if _, markErr := os.Stat(filepath.Join(req.CWD, "input-received")); markErr != nil || !errors.Is(err, context.DeadlineExceeded) {
					t.Fatal("expected the execution window to expire after sending input")
				}
			}
			if state, err := p.Inspect(context.Background(), req.ProviderID, got.Process); err != nil || state != domain.ProcessAbsent {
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
						if err := p.Cancel(context.Background(), req.ProviderID, *e.Process, "old-claim"); !errors.Is(err, domain.PreconditionFailed) {
							t.Error("accepted a stale claim at the launch gate")
						}
						return p.Cancel(context.Background(), req.ProviderID, *e.Process, req.ClaimToken)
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
		modes := []string{"cancelled", "cancel-lost"}
		if transport == "acp" {
			modes = append(modes, "cancel-conflict", "cancel-case-envelope", "cancel-case-stop-reason")
		} else {
			modes = append(modes, "cancel-uppercase-status")
		}
		for _, mode := range modes {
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
				if err := p.Cancel(ctx, req.ProviderID, id, "stale-claim"); !errors.Is(err, domain.PreconditionFailed) {
					t.Fatal("cancel accepted a stale claim")
				}
				if err := p.Cancel(ctx, req.ProviderID, id, req.ClaimToken); err != nil {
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
					if transport == "acp" && got.receipt.AcceptedAt == nil {
						t.Error("lost input acceptance from matching ACP text updates")
					}
					if transport == "non-interactive" && (got.receipt.AcceptedAt != nil) != (mode == "cancelled") {
						t.Errorf("unexpected input acceptance for %s: %t", mode, got.receipt.AcceptedAt != nil)
					}
					if mode == "cancel-conflict" {
						if _, err := os.Stat(filepath.Join(req.CWD, "trailing-frames-written")); err != nil {
							t.Fatal("fixture did not write the conflicting stop after stdin closed")
						}
					}
					if strings.HasPrefix(mode, "cancel-case-") {
						if _, err := os.Stat(filepath.Join(req.CWD, "prompt-result-written")); err != nil {
							t.Fatal("fixture did not write its cancel result and receive EOF")
						}
					}
					if mode == "cancelled" {
						if got.err != nil || got.receipt.State != domain.RunAborted || got.receipt.FinishedAt == nil {
							t.Fatal("cancel receipt did not prove termination")
						}
						if transport == "acp" && got.receipt.Text != "hello world after cancel" {
							t.Fatalf("lost ACP text sent before the cancel receipt: %q", got.receipt.Text)
						}
					} else if got.err == nil || got.receipt.State != domain.RunUnknown || got.receipt.FinishedAt != nil {
						t.Fatalf("unproven cancellation returned state=%s finished=%t err=%v", got.receipt.State, got.receipt.FinishedAt != nil, got.err)
					}
				case <-ctx.Done():
					t.Fatal("timed out waiting for the terminal receipt")
				}
			})
		}
	}
}

func TestNonInteractiveInputDelivery(t *testing.T) {
	for _, tc := range []struct {
		mode              string
		cancelBeforeInput bool
		state             domain.RunState
		text              string
		accepted          bool
		exit              int
		wantErr           error
	}{
		{"cancel-before-input", true, domain.RunAborted, "", false, 2, nil},
		{"success-before-input", true, "", "", false, 0, domain.Unavailable},
		{"empty-prompt", false, domain.RunSucceeded, "reply", true, 0, nil},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			w, dir := startNonInteractiveFixture(t, ctx, tc.mode)
			defer func() {
				if exit, absent, _ := w.finish(nil); exit != tc.exit || !absent {
					t.Errorf("fixture exit=%d absent=%t, want exit=%d with process absent", exit, absent, tc.exit)
				}
			}()
			req := domain.RunRequest{SystemPrompt: "trusted system instructions"}
			var stop chan struct{}
			if tc.cancelBeforeInput {
				if !awaitFixture(ctx, dir, "cancel-ready") {
					t.Fatal("fixture did not start after the launch gate opened")
				}
				req.Prompt = "unsent input"
				stop = make(chan struct{})
				close(stop)
			}
			got, err := runNonInteractive(w, req, stop, &activitySink{})
			if got.state != tc.state || got.accepted != tc.accepted || got.text != tc.text || !errors.Is(err, tc.wantErr) {
				t.Fatalf("state=%q text=%q accepted=%t err=%v, want state=%q text=%q accepted=%t err=%v",
					got.state, got.text, got.accepted, err, tc.state, tc.text, tc.accepted, tc.wantErr)
			}
		})
	}
}

func TestNonInteractiveCancellationAfterReceipt(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	w, dir := startNonInteractiveFixture(t, ctx, "cancel-after-receipt")
	defer func() {
		if exit, absent, _ := w.finish(nil); exit != 2 || !absent {
			t.Errorf("fixture exit=%d absent=%t, want exit=2 with process absent", exit, absent)
		}
	}()

	terminal := make(chan json.RawMessage)
	stop := make(chan struct{})
	relayDone := make(chan error, 1)
	go func() {
		defer close(terminal)
		raw, err := w.next(nil)
		if err != nil {
			relayDone <- err
			return
		}
		select {
		case terminal <- raw:
			close(stop)
		case <-ctx.Done():
			relayDone <- ctx.Err()
			return
		}
		_, err = w.next(nil)
		relayDone <- err
	}()

	req := domain.RunRequest{Prompt: "fixture input", SystemPrompt: "trusted system instructions"}
	adapter := &wire{ctx: ctx, input: w.input, incoming: terminal, identity: w.identity}
	got, err := runNonInteractive(adapter, req, stop, &activitySink{})
	if eof := <-relayDone; !errors.Is(eof, io.EOF) {
		t.Fatalf("fixture did not close stdout after the late cancel request: %v", eof)
	}
	if _, err := os.Stat(filepath.Join(dir, "cancel-received")); err != nil {
		t.Fatalf("fixture did not receive SIGTERM: %v", err)
	}
	if got.state != "" || got.accepted || !errors.Is(err, domain.Unavailable) {
		t.Fatalf("late cancellation returned state=%q accepted=%t err=%v, want inconclusive receipt", got.state, got.accepted, err)
	}
}

func TestNonInteractiveCancellationAfterPartialInput(t *testing.T) {
	p, req := genericFixture(t, "non-interactive", "cancel-partial-input")
	req.Prompt = strings.Repeat("partial input", 1<<20)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	bound := make(chan domain.ProcessIdentity, 1)
	released := make(chan error, 1)
	go func() {
		select {
		case id := <-bound:
			if !awaitFixture(ctx, req.CWD, "partial-input-received") {
				released <- errors.New("fixture did not receive partial input")
				return
			}
			if err := p.Cancel(ctx, req.ProviderID, id, req.ClaimToken); err != nil {
				released <- err
				return
			}
			released <- os.WriteFile(filepath.Join(req.CWD, "release"), nil, 0600)
		case <-ctx.Done():
			released <- ctx.Err()
		}
	}()
	accepted := false
	got, err := p.Run(ctx, req, func(e domain.ProviderEvent) error {
		if e.Process != nil {
			bound <- *e.Process
		}
		accepted = accepted || e.AcceptedAt != nil
		return nil
	})
	if err := <-released; err != nil {
		t.Fatal(err)
	}
	if got.State != domain.RunUnknown || err == nil || got.FinishedAt != nil || accepted || got.AcceptedAt != nil {
		t.Fatalf("partially written input returned state=%s err=%v finished=%t accepted=%t", got.State, err, got.FinishedAt != nil, accepted || got.AcceptedAt != nil)
	}
}

func TestGenericAdapterRequiresSelectionAndBinding(t *testing.T) {
	_, req := genericFixture(t, "acp", "must-not-start")
	p := testRegistry(t, nil, t.TempDir())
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

type invalidMemberBinding struct{ name, url, token string }

var invalidMemberBindings = []invalidMemberBinding{
	{"retired", "http://127.0.0.1:7310" + retiredMCPPath, fixtureClaim},
	{"no-endpoint", "", fixtureClaim},
	{"no-token", fixtureMCPURL, ""},
	{"invalid-token", fixtureMCPURL, fixtureClaim + "\r\n"},
	{"query", fixtureMCPURL + "?member_id=another-member", fixtureClaim},
	{"empty-query", fixtureMCPURL + "?", fixtureClaim},
	{"fragment", fixtureMCPURL + "#", fixtureClaim},
	{"trailing-slash", fixtureMCPURL + "/", fixtureClaim},
	{"escaped-path", "http://127.0.0.1:7310/api/v1/%6dember-tools/mcp", fixtureClaim},
	{"external-host", "http://192.0.2.1:7310" + domain.MemberMCPPath, fixtureClaim},
	{"hostname", "http://localhost:7310" + domain.MemberMCPPath, fixtureClaim},
	{"userinfo", "http://user@127.0.0.1:7310" + domain.MemberMCPPath, fixtureClaim},
	{"no-port", "http://127.0.0.1" + domain.MemberMCPPath, fixtureClaim},
	{"zero-port", "http://127.0.0.1:0" + domain.MemberMCPPath, fixtureClaim},
	{"invalid-port", "http://127.0.0.1:65536" + domain.MemberMCPPath, fixtureClaim},
	{"scheme", "https://127.0.0.1:7310" + domain.MemberMCPPath, fixtureClaim},
	{"other-endpoint", "http://127.0.0.1:7310/api/v1/other-tools/mcp", fixtureClaim},
}

func TestGenericAdapterRejectsForgedMCPBinding(t *testing.T) {
	for _, tc := range append(invalidMemberBindings, invalidMemberBinding{"member-token", fixtureMCPURL, "another-execution"}) {
		t.Run(tc.name, func(t *testing.T) {
			p, req := genericFixture(t, "acp", "mcp")
			req.MCPURL, req.MCPToken = tc.url, tc.token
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

func TestRetiredMCPRequestDoesNotBecomePlainAdapterTurn(t *testing.T) {
	p, req := genericFixture(t, "acp", "end")
	req.MCPURL = "http://127.0.0.1:7310" + retiredMCPPath
	got, err := p.Run(t.Context(), req, func(domain.ProviderEvent) error {
		t.Error("retired binding reached an adapter without member tools")
		return nil
	})
	if !errors.Is(err, domain.Invalid) || got.State != domain.RunNotStarted || got.Process.PID != 0 {
		t.Fatal("retired request was downgraded to an ordinary turn")
	}
}

func TestAdapterTelemetryAndPromptCacheMeta(t *testing.T) {
	t.Run("non-interactive/telemetry", func(t *testing.T) {
		p, req := genericFixture(t, "non-interactive", "telemetry")
		req.ContextGeneration = "ni-gen-1"
		req.PromptCacheKey = fixturePromptCacheKey
		got, err := p.Run(context.Background(), req, func(domain.ProviderEvent) error { return nil })
		if err != nil || got.State != domain.RunSucceeded || got.Text != "reply" {
			t.Fatalf("unexpected receipt: %+v, err=%v", got, err)
		}
		if got.Usage == nil || got.Usage.InputTokens != 12 || got.Usage.CacheReadTokens != 4 || got.Usage.OutputTokens != 7 {
			t.Fatalf("usage = %+v", got.Usage)
		}
		if got.ContextWindow == nil || got.ContextWindow.Model != "ni-model" || got.ContextWindow.Generation != "ni-gen-1" ||
			got.ContextWindow.WindowTokens != 64000 || got.ContextWindow.LatestTokens == nil || *got.ContextWindow.LatestTokens != 16 {
			t.Fatalf("contextWindow = %+v", got.ContextWindow)
		}
		if got.Provider == nil || got.Provider.PromptCacheKeyApplied == nil || !*got.Provider.PromptCacheKeyApplied {
			t.Fatalf("provider evidence = %+v", got.Provider)
		}
	})

	t.Run("non-interactive/telemetry-bad-usage", func(t *testing.T) {
		p, req := genericFixture(t, "non-interactive", "telemetry-bad-usage")
		got, err := p.Run(context.Background(), req, func(domain.ProviderEvent) error { return nil })
		if got.State != domain.RunUnknown || err == nil {
			t.Fatalf("expected invalid telemetry to yield RunUnknown + error, got %+v err=%v", got, err)
		}
	})

	t.Run("acp/prompt-cache-meta", func(t *testing.T) {
		p, req := genericFixture(t, "acp", "prompt-cache-meta")
		req.PromptCacheKey = fixturePromptCacheKey
		got, err := p.Run(context.Background(), req, func(domain.ProviderEvent) error { return nil })
		if err != nil || got.State != domain.RunSucceeded {
			t.Fatalf("acp prompt-cache-meta = %+v, err=%v", got, err)
		}
		if got.Provider == nil || got.Provider.PromptCacheKeyApplied == nil || !*got.Provider.PromptCacheKeyApplied {
			t.Fatalf("expected PromptCacheKeyApplied=true from _meta, got %+v", got.Provider)
		}
	})
}
