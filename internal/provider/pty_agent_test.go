//go:build darwin || linux

package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestRestrictedPTYAgent(t *testing.T) {
	if !terminalSandboxAvailable() {
		if os.Getenv("AW_REQUIRE_OFFLINE_SANDBOX_TEST") == "1" {
			t.Fatal("terminal kernel sandbox is required")
		}
		t.Skip("terminal kernel sandbox is unavailable")
	}
	adapter := filepath.Join(t.TempDir(), "pty-agent-fixture")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", adapter, "./testdata/ptyagent")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build PTY agent fixture: %v\n%s", err, out)
	}
	body, err := os.ReadFile(adapter)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	agent := map[string]string{
		"id": "test-pty-agent", "path": adapter, "version": "1.0", "transport": "pty",
		"sha256": hex.EncodeToString(sum[:]), "profile": "pty-agent-v1",
	}
	manual := map[string]string{
		"id": "test-pty-manual", "path": adapter, "version": "1.0", "transport": "pty",
		"sha256": hex.EncodeToString(sum[:]),
	}
	config, err := json.Marshal([]map[string]string{agent, manual})
	if err != nil {
		t.Fatal(err)
	}
	runtime := t.TempDir()
	registry, err := NewProductionRegistry(nil, runtime, string(config))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = registry.Close() })
	if !registry.OrdinaryKernelRun(agent["id"]) || registry.OrdinaryKernelRun(manual["id"]) {
		t.Fatal("the agent must require kernel reconciliation without changing manual terminal admission")
	}
	t.Setenv("AW_PTY_AGENT_FIXTURE_HOST", "fixture-only")
	hostFile := filepath.Join(t.TempDir(), "synthetic-credential")
	const contents = "fixture credential bytes"
	if err := os.WriteFile(hostFile, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	const claim = "pty-agent-fixture-claim"
	request := domain.RunRequest{ProviderID: agent["id"], SessionID: "synthetic-pty-session",
		ClaimToken: claim, Prompt: strings.Repeat("问题\n\x1b[A", 600), CWD: filepath.Dir(hostFile), SystemPrompt: hostFile}

	t.Run("manual-registration", func(t *testing.T) {
		req := request
		req.ProviderID = manual["id"]
		receipt, err := registry.Run(t.Context(), req, func(domain.ProviderEvent) error {
			return errors.New("manual terminal unexpectedly launched through the scheduler")
		})
		if receipt.State != domain.RunNotStarted || !errors.Is(err, domain.Unavailable) || receipt.Process.PID != 0 {
			t.Fatalf("manual registration: receipt=%+v err=%v", receipt, err)
		}
	})
	t.Run("gated-launch", func(t *testing.T) {
		var identity domain.ProcessIdentity
		receipt, err := registry.Run(t.Context(), request, func(event domain.ProviderEvent) error {
			if event.Process == nil || identity != (domain.ProcessIdentity{}) {
				return errors.New("terminal activity escaped the rejected launch gate")
			}
			identity = *event.Process
			return domain.Forbidden
		})
		if receipt.State != domain.RunNotStarted || !errors.Is(err, domain.Forbidden) ||
			identity.PID <= 1 || receipt.AcceptedAt != nil {
			t.Fatalf("rejected launch: receipt=%+v process=%+v err=%v", receipt, identity, err)
		}
		if state, err := registry.Inspect(t.Context(), request.ProviderID, identity); state != domain.ProcessAbsent || err != nil {
			t.Fatalf("rejected gate left a process running: state=%s err=%v", state, err)
		}
	})
	t.Run("cancel-before-permit", func(t *testing.T) {
		var identity domain.ProcessIdentity
		receipt, err := registry.Run(t.Context(), request, func(event domain.ProviderEvent) error {
			if event.Process == nil || identity != (domain.ProcessIdentity{}) {
				return errors.New("terminal activity escaped a cancelled launch gate")
			}
			identity = *event.Process
			return registry.Cancel(t.Context(), request.ProviderID, identity, claim)
		})
		if err != nil || receipt.State != domain.RunAborted || receipt.FinishedAt == nil ||
			identity.PID <= 1 || receipt.AcceptedAt != nil {
			t.Fatalf("cancelled launch: receipt=%+v process=%+v err=%v", receipt, identity, err)
		}
		if state, err := registry.Inspect(t.Context(), request.ProviderID, identity); state != domain.ProcessAbsent || err != nil {
			t.Fatalf("cancelled gate left a process running: state=%s err=%v", state, err)
		}
	})
	t.Run("success-and-kernel-boundary", func(t *testing.T) {
		req := request
		req.Model = "sandbox"
		var identity domain.ProcessIdentity
		var deltas []string
		receipt, err := registry.Run(t.Context(), req, func(event domain.ProviderEvent) error {
			if event.Process != nil {
				identity = *event.Process
			}
			if event.Activity != nil && event.Activity.Text != "" {
				deltas = append(deltas, event.Activity.Text)
			}
			return nil
		})
		const probe = "read_denied=true write_denied=true private_write=true fork_denied=true env_absent=true"
		if err != nil || receipt.State != domain.RunSucceeded || receipt.AcceptedAt == nil ||
			receipt.FinishedAt == nil || identity.PID <= 1 || receipt.Process != identity ||
			receipt.Provider == nil || !receipt.Provider.Trust.Sandboxed() || receipt.Text != req.Prompt+probe ||
			!slices.Equal(deltas, []string{req.Prompt, probe}) {
			t.Fatalf("terminal run: state=%s process=%+v evidence=%+v accepted=%t completed=%t reply_match=%t delta_lengths=%v err=%v",
				receipt.State, receipt.Process, receipt.Provider, receipt.AcceptedAt != nil, receipt.FinishedAt != nil,
				receipt.Text == req.Prompt+probe, deltaLengths(deltas), err)
		}
		if body, err := os.ReadFile(hostFile); err != nil || string(body) != contents {
			t.Fatalf("outside file changed: intact=%t err=%v", string(body) == contents, err)
		}
	})
	t.Run("claim-bound-cancellation", func(t *testing.T) {
		req := request
		req.Model = "cancel"
		ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
		defer stop()
		var identity domain.ProcessIdentity
		var requested bool
		receipt, err := registry.Run(ctx, req, func(event domain.ProviderEvent) error {
			if event.Process != nil {
				identity = *event.Process
			}
			if event.Activity == nil || event.Activity.Text != "waiting" {
				return nil
			}
			if err := registry.Cancel(ctx, request.ProviderID, identity, "wrong-claim"); !errors.Is(err, domain.PreconditionFailed) {
				return fmt.Errorf("wrong claim cancellation: %v", err)
			}
			requested = true
			return registry.Cancel(ctx, request.ProviderID, identity, claim)
		})
		if err != nil || receipt.State != domain.RunAborted || receipt.FinishedAt == nil || !requested {
			t.Fatalf("cancelled terminal: receipt=%+v signal_requested=%t err=%v", receipt, requested, err)
		}
		if state, err := registry.Inspect(ctx, request.ProviderID, identity); state != domain.ProcessAbsent || err != nil {
			t.Fatalf("cancelled terminal remained active: state=%s err=%v", state, err)
		}
	})
	for _, label := range []string{"false-success", "disconnect", "mismatch", "stale-request", "failed"} {
		t.Run(label, func(t *testing.T) {
			req := request
			req.Model = label
			var activity bool
			receipt, err := registry.Run(t.Context(), req, func(event domain.ProviderEvent) error {
				activity = activity || event.Activity != nil && event.Activity.Text != ""
				return nil
			})
			want := domain.RunUnknown
			if label == "failed" {
				want = domain.RunFailed
			}
			if receipt.State != want || (want == domain.RunUnknown && receipt.FinishedAt != nil) ||
				(want == domain.RunFailed && receipt.FinishedAt == nil) {
				t.Fatalf("terminal receipt state=%s want=%s finished=%t err=%v", receipt.State, want, receipt.FinishedAt != nil, err)
			}
			if label == "stale-request" && (activity || receipt.AcceptedAt != nil) {
				t.Fatalf("unmatched terminal frame was delivered: activity=%t accepted=%t", activity, receipt.AcceptedAt != nil)
			}
		})
	}
	t.Run("telemetry", func(t *testing.T) {
		req := request
		req.Model = "telemetry"
		req.Prompt = "ok"
		req.PromptCacheKey = "pty-cache-1"
		req.ContextGeneration = "pty-gen-1"
		receipt, err := registry.Run(t.Context(), req, func(domain.ProviderEvent) error { return nil })
		if err != nil || receipt.State != domain.RunSucceeded || receipt.Text != "pty-tele-reply" {
			t.Fatalf("pty telemetry = %+v, err=%v", receipt, err)
		}
		if receipt.Usage == nil || receipt.Usage.InputTokens != 18 || receipt.Usage.CacheReadTokens != 6 || receipt.Usage.OutputTokens != 9 {
			t.Fatalf("pty usage = %+v", receipt.Usage)
		}
		if receipt.ContextWindow == nil || receipt.ContextWindow.Model != "pty-model-1" ||
			receipt.ContextWindow.WindowTokens != 32000 || receipt.ContextWindow.LatestTokens == nil || *receipt.ContextWindow.LatestTokens != 24 {
			t.Fatalf("pty contextWindow = %+v", receipt.ContextWindow)
		}
		if receipt.Provider == nil || receipt.Provider.PromptCacheKeyApplied == nil || !*receipt.Provider.PromptCacheKeyApplied {
			t.Fatalf("pty provider evidence = %+v", receipt.Provider)
		}
	})
	t.Run("bad-delta-telemetry", func(t *testing.T) {
		req := request
		req.Model = "bad-delta-telemetry"
		req.Prompt = "ok"
		receipt, err := registry.Run(t.Context(), req, func(domain.ProviderEvent) error { return nil })
		if err == nil || receipt.State != domain.RunUnknown {
			t.Fatalf("expected delta telemetry rejection, got state=%s err=%v", receipt.State, err)
		}
	})
}

func deltaLengths(deltas []string) []int {
	lengths := make([]int, len(deltas))
	for i, delta := range deltas {
		lengths[i] = len(delta)
	}
	return lengths
}
