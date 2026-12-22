//go:build darwin || linux

package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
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
	adapter, digest := buildPTYAgent(t)
	agent := map[string]string{
		"id": "test-pty-agent", "path": adapter, "version": "1.0", "transport": "pty",
		"sha256": digest, "profile": "pty-agent-v1",
	}
	manual := map[string]string{
		"id": "test-pty-manual", "path": adapter, "version": "1.0", "transport": "pty",
		"sha256": digest,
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
		testPTYAgentCancellation(t, registry, request)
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

func buildPTYAgent(t *testing.T) (string, string) {
	t.Helper()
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
	return adapter, hex.EncodeToString(sum[:])
}

func TestPTYAgentCapabilities(t *testing.T) {
	adapter, digest := buildPTYAgent(t)
	const id, claim = "test-pty-session", "synthetic-pty-control-claim"
	for _, direct := range []bool{true, false} {
		t.Run(fmt.Sprintf("direct=%t", direct), func(t *testing.T) {
			if !direct && !terminalSandboxAvailable() {
				t.Skip("terminal kernel sandbox is unavailable")
			}
			ctx, stop := context.WithTimeout(t.Context(), 60*time.Second)
			defer stop()
			config, err := json.Marshal([]map[string]any{{
				"id": id, "path": adapter, "version": "1.0", "transport": "pty", "sha256": digest, "profile": "pty-agent-v1",
				"direct": direct, "resume": true, "compact": true, "workspace": true, "mcp": true, "network": true,
				"accounts": true, "account_spec": map[string]string{
					"home_env_var": "AW_TEST_PTY_HOME", "credential_file": "synthetic-login", "login_command_template": "fixture login",
				},
			}, {
				"id": "test-pty-none", "path": adapter, "version": "1.0", "transport": "pty", "sha256": digest, "profile": "pty-agent-v1",
				"direct": direct,
			}})
			if err != nil {
				t.Fatal(err)
			}
			registry, err := NewProductionRegistry(nil, t.TempDir(), string(config))
			if err != nil {
				t.Fatal(err)
			}
			defer registry.Close()
			status, err := registry.ProbeProvider(ctx, id)
			caps := status.Capabilities
			if err != nil || !status.PTYAgent || !caps.Terminal || !caps.Resume || !caps.Compact || !caps.Workspace || !caps.MCPToolRoute || !caps.Network || !caps.Accounts ||
				caps.Direct != direct || registry.OrdinaryKernelRun(id) == direct {
				t.Fatalf("PTY capability probe: %+v %v", status, err)
			}
			trust := domain.ProviderSandbox
			if direct {
				trust = domain.TrustedLocal
			}
			req := domain.RunRequest{ProviderID: id, SessionID: "platform", ClaimToken: claim, Prompt: "fresh", CWD: t.TempDir(),
				Model: "session", ContextGeneration: "pty-gen"}
			t.Run("claim-bound-cancellation", func(t *testing.T) {
				testPTYAgentCancellation(t, registry, req)
			})
			for _, want := range []string{"new", "continued"} {
				var bound, accepted int
				got, err := registry.Run(ctx, req, func(e domain.ProviderEvent) error {
					if e.Process != nil {
						bound++
						if e.Process.PID <= 1 || e.Selection.ID != id || !e.Selection.Bound() || e.NativeWorker != nil {
							return domain.PreconditionFailed
						}
					}
					if e.AcceptedAt != nil {
						accepted++
						if e.NativeSessionID != "saved-pty" {
							return domain.PreconditionFailed
						}
					}
					return nil
				})
				if err != nil || got.State != domain.RunSucceeded || got.Text != want || got.NativeSessionID != "saved-pty" ||
					got.Provider == nil || got.Provider.Trust != trust || got.ContextWindow == nil || got.ContextWindow.NativeSessionID != "saved-pty" ||
					bound != 1 || accepted != 1 {
					t.Fatalf("PTY session: %+v %v, bound=%d accepted=%d", got, err, bound, accepted)
				}
				req.NativeSessionID, req.Prompt = got.NativeSessionID, "again"
			}
			for _, model := range []string{"wrong-session", "missing-session", "no-receipt"} {
				mismatch := req
				mismatch.Model = model
				var delivered bool
				got, err := registry.Run(ctx, mismatch, func(e domain.ProviderEvent) error {
					delivered = delivered || e.AcceptedAt != nil || e.Activity != nil
					return nil
				})
				if err == nil || got.State != domain.RunUnknown || got.Text != "" || got.NativeSessionID != "" || got.Provider != nil || delivered {
					t.Fatalf("unconfirmed session %s: %+v %v, delivered=%t", model, got, err, delivered)
				}
			}
			for _, model := range []string{"session", "wrong-session", "missing-session", "no-receipt", "chat-receipt", "compact-delta"} {
				compact := req
				compact.Model, compact.ClaimToken, compact.SystemPrompt = model, "", "must be cleared"
				var bound *domain.ProcessIdentity
				compact.BindCompaction = func(e domain.ProviderEvent) error {
					if bound != nil || e.Process == nil || e.Selection.ID != id || e.Activity != nil || e.AcceptedAt != nil {
						return domain.PreconditionFailed
					}
					bound = e.Process
					return nil
				}
				got, err := registry.Compact(ctx, compact)
				if bound == nil || got.Process != *bound || got.NativeSessionID != req.NativeSessionID {
					t.Fatalf("compaction binding %s: %+v %v", model, got, err)
				}
				if model == "session" {
					if err != nil || got.State != domain.CompactionCompleted || got.Provider == nil ||
						got.Provider.Trust != trust || got.Provider.Outcome == domain.ModelResponse {
						t.Fatalf("compaction: %+v %v", got, err)
					}
				} else if err == nil || got.State != domain.CompactionRequested || got.Provider != nil {
					t.Fatalf("unconfirmed compaction %s: %+v %v", model, got, err)
				}
				if state, err := registry.Inspect(ctx, id, got.Process); err != nil || state != domain.ProcessAbsent {
					t.Fatalf("compactor remained active: state=%s err=%v", state, err)
				}
			}
			accountRoot, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			req.AccountID, req.AccountRevision, req.Model, req.NativeSessionID = "synthetic-pty-account", 1, "account", ""
			req.AccountHome = filepath.Join(accountRoot, string(req.AccountID))
			if err := os.Mkdir(req.AccountHome, 0700); err != nil {
				t.Fatal(err)
			}
			ignore := func(domain.ProviderEvent) error { return nil }
			if got, err := registry.Run(ctx, req, ignore); !errors.Is(err, domain.PreconditionFailed) || got.Process.PID != 0 {
				t.Fatalf("missing account started: state=%s error=%v", got.State, err)
			}
			if err := os.WriteFile(filepath.Join(req.AccountHome, "synthetic-login"), []byte("fixture-only"), 0600); err != nil {
				t.Fatal(err)
			}
			if got, err := registry.Run(ctx, req, ignore); err != nil || got.State != domain.RunSucceeded || got.Text != "account" {
				t.Fatalf("account environment: state=%s error=%v", got.State, err)
			}
			const token = "synthetic-pty-member-token"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != domain.MemberMCPPath || r.Header.Get("Authorization") != "Bearer "+token {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			defer server.Close()
			if err := os.WriteFile(filepath.Join(req.CWD, "workspace-input"), []byte("allowed"), 0600); err != nil {
				t.Fatal(err)
			}
			req.Model, req.ClaimToken, req.MCPURL, req.MCPToken = "mcp", token, server.URL+domain.MemberMCPPath, token
			req.NetworkMode = domain.NetworkPublicEgress
			if !direct {
				req.ThinkingLevel = "proxied"
			}
			var activity strings.Builder
			got, err := registry.Run(ctx, req, func(e domain.ProviderEvent) error {
				if e.Activity != nil {
					activity.WriteString(e.Activity.Text)
				}
				return nil
			})
			if err != nil || got.State != domain.RunSucceeded || got.Text != "ok [已脱敏]" || activity.String() != got.Text || got.ContextWindow != nil {
				t.Fatalf("member MCP: state=%s, text_ok=%t, stream_ok=%t, metadata_ok=%t, error=%t",
					got.State, got.Text == "ok [已脱敏]", activity.String() == "ok [已脱敏]", got.ContextWindow == nil, err != nil)
			}
			if data, err := os.ReadFile(filepath.Join(req.CWD, "workspace-output")); err != nil || string(data) != "done" {
				t.Fatalf("workspace output missing: %v", err)
			}
			req.ProviderID, req.Model = "test-pty-none", "no-mcp"
			req.AccountHome, req.AccountID, req.AccountRevision = "", "", 0
			req.NetworkMode, req.ThinkingLevel = domain.NetworkOffline, ""
			got, err = registry.Run(ctx, req, ignore)
			if err != nil || got.State != domain.RunSucceeded || got.Text != "no-mcp" {
				t.Fatalf("disabled MCP: state=%s, error=%t", got.State, err != nil)
			}
		})
	}
	t.Run("before-ready", func(t *testing.T) {
		driver, err := NewAdapterDriver(AdapterDescriptor{
			ID: id, Path: adapter, Version: "1.0", Transport: TransportPTY, PTYAgent: true, Timeout: 10 * time.Second,
			Args: []string{"stop-before-ready"}, Capabilities: domain.DriverCapabilities{Direct: true, Compact: true, Resume: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer driver.Close()
		got, err := driver.(SessionCompactor).Compact(t.Context(), domain.RunRequest{
			ProviderID: id, SessionID: "platform", NativeSessionID: "saved-pty", CWD: t.TempDir(),
		})
		if err == nil || got.State != domain.CompactionFailed || got.Process.PID <= 1 || got.Provider != nil {
			t.Fatalf("unissued compaction: %+v %v", got, err)
		}
	})
}

func testPTYAgentCancellation(t *testing.T, registry *DriverRegistry, request domain.RunRequest) {
	t.Helper()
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
		return registry.Cancel(ctx, request.ProviderID, identity, request.ClaimToken)
	})
	if err != nil || receipt.State != domain.RunAborted || receipt.FinishedAt == nil || !requested {
		t.Fatalf("cancelled terminal: receipt=%+v signal_requested=%t err=%v", receipt, requested, err)
	}
	if state, err := registry.Inspect(ctx, request.ProviderID, identity); state != domain.ProcessAbsent || err != nil {
		t.Fatalf("cancelled terminal remained active: state=%s err=%v", state, err)
	}
}
