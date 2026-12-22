package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestProbeDoesNotClaimAppendInputFromHistory(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	p := testRegistry(t, map[string]string{"pi": fixture(t, "pi", "ok"), "codex": fixture(t, "codex", "ok")}, t.TempDir())
	for _, id := range []string{"pi", "codex"} {
		status, err := p.ProbeProvider(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if !status.ObservedCapabilities.Resume {
			t.Fatalf("%s: local history handshake did not complete", status.ID)
		}
		if status.ObservedCapabilities.AppendInput || status.Connectivity != domain.ConnectivityUnchecked || status.ObservedCapabilities.Sandbox {
			t.Errorf("%s: append_input=%t connectivity=%s sandbox=%t", status.ID, status.ObservedCapabilities.AppendInput, status.Connectivity, status.ObservedCapabilities.Sandbox)
		}
	}
}

func TestCodexOptionalProbeTimeoutKeepsVerifiedLaunchBinding(t *testing.T) {
	for _, tc := range []struct {
		mode       string
		wantResume bool
	}{
		{"probe-stalls-history", false},
		{"probe-stalls-steer", true},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Setenv("CODEX_HOME", t.TempDir())
			root := t.TempDir()
			p := testRegistry(t, map[string]string{"codex": fixture(t, "codex", tc.mode)}, root)
			t.Cleanup(func() {
				if err := p.Close(); err != nil {
					t.Error(err)
				}
			})
			status, err := p.ProbeProvider(t.Context(), "codex")
			if err != nil || status.Account != domain.AccountLoggedIn || !status.Selection().Bound() ||
				status.ObservedCapabilities.Resume != tc.wantResume || status.ObservedCapabilities.AppendInput {
				t.Fatalf("probe changed verified account or claimed an unavailable capability: %+v, %v", status, err)
			}
			const claimToken = "provider-probe-fixture"
			receipt, err := p.Run(t.Context(), domain.RunRequest{
				ProviderID: "codex", CWD: root, SessionID: "provider-probe", Prompt: "only new input",
				MCPURL: "http://127.0.0.1:1" + domain.MemberMCPPath, MCPToken: claimToken, ClaimToken: claimToken,
			}, nil)
			if err != nil || receipt.State != domain.RunSucceeded || receipt.Provider == nil ||
				receipt.Provider.Selection != status.Selection() {
				t.Fatalf("verified Codex installation did not launch: state=%s reason=%q, %v", receipt.State, receipt.Reason, err)
			}
		})
	}
}

func TestPiProbeAccountUsesActiveModel(t *testing.T) {
	tests := []struct {
		name, provider, model, response string
		exit                            string
		want                            domain.AccountState
	}{
		{"anthropic_ready", "anthropic", "claude-sonnet-4-6", `{"provider":"anthropic","status":"ready","authType":"api_key"}`, "0", domain.AccountLoggedIn},
		{"google_no_credentials", "google", "gemini-2.5-pro", `{"provider":"google","status":"not_ready","reason":"credentials_not_configured"}`, "1", domain.AccountLoggedOut},
		{"openai_oauth", "openai-codex", "gpt-5.4", `{"provider":"openai-codex","status":"ready","authType":"oauth"}`, "0", domain.AccountLoggedIn},
		{"vendor_mismatch", "anthropic", "claude-sonnet-4-6", `{"provider":"openai-codex","status":"ready","authType":"oauth"}`, "0", domain.AccountUnknown},
		{"expired", "google", "gemini-2.5-pro", `{"provider":"google","status":"not_ready","reason":"oauth_expired","authType":"oauth"}`, "1", domain.AccountUnknown},
		{"invalid", "google", "gemini-2.5-pro", `{"provider":"google","status":"invalid","reason":"credentials_not_configured"}`, "2", domain.AccountUnknown},
		{"not_ready_without_reason", "google", "gemini-2.5-pro", `{"provider":"google","status":"not_ready"}`, "1", domain.AccountUnknown},
		{"unexpected_exit", "google", "gemini-2.5-pro", `{"provider":"google","status":"not_ready","reason":"credentials_not_configured"}`, "0", domain.AccountUnknown},
		{"no_model", "unknown", "unknown", `{"provider":"openai-codex","status":"ready","authType":"oauth"}`, "0", domain.AccountUnknown},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
			root := t.TempDir()
			t.Setenv("AW_PI_PROBE_PROVIDER", tc.provider)
			t.Setenv("AW_PI_PROBE_MODEL", tc.model)
			t.Setenv("AW_PI_PROBE_RESPONSE", tc.response)
			t.Setenv("AW_PI_PROBE_EXIT", tc.exit)

			script := fmt.Sprintf("#!/bin/sh\nexec %q -test.run '^TestPiAccountProbeFixture$' -- \"$@\"\n", os.Args[0])
			executable := packageFixture(t, "pi", script)
			p := testRegistry(t, map[string]string{"pi": executable, "codex": filepath.Join(root, "no-codex")}, t.TempDir())
			got, err := p.ProbeProvider(context.Background(), "pi")
			if err != nil {
				t.Fatal(err)
			}
			if got.Account != tc.want || got.Connectivity != domain.ConnectivityUnchecked {
				t.Errorf("account=%s connectivity=%s, want account=%s connectivity=unchecked", got.Account, got.Connectivity, tc.want)
			}
		})
	}
}

func TestPiAccountProbeFixture(t *testing.T) {
	i := slices.Index(os.Args, "--")
	if i < 0 {
		return
	}
	args := os.Args[i+1:]
	switch args[0] {
	case "--version":
		fmt.Println("1.5.2")
	case "auth":
		provider, model := os.Getenv("AW_PI_PROBE_PROVIDER"), os.Getenv("AW_PI_PROBE_MODEL")
		want := "auth check --provider " + provider + " --model " + model + " --json --no-refresh"
		if provider != "unknown" && strings.Join(args, " ") != want {
			os.Exit(10)
		}
		fmt.Println(os.Getenv("AW_PI_PROBE_RESPONSE"))
		switch os.Getenv("AW_PI_PROBE_EXIT") {
		case "1":
			os.Exit(1)
		case "2":
			os.Exit(2)
		}
	default:
		in := json.NewDecoder(os.Stdin)
		for {
			var frame struct{ ID, Type string }
			if in.Decode(&frame) != nil {
				break
			}
			state := map[string]any{"sessionId": "session", "model": map[string]string{
				"provider": os.Getenv("AW_PI_PROBE_PROVIDER"), "id": os.Getenv("AW_PI_PROBE_MODEL")}}
			if frame.Type == "get_entries" {
				state = map[string]any{"entries": []any{}}
			}
			emit(map[string]any{"id": frame.ID, "type": "response", "command": frame.Type, "success": true, "data": state})
		}
	}
	os.Exit(0)
}

func TestProviderEvidenceUsesLaunchedExecutableOnReprobe(t *testing.T) {
	ctx := context.Background()
	t.Setenv("CODEX_HOME", t.TempDir())
	a, b := fixture(t, "codex", "ok"), fixture(t, "codex", "invalid")
	root := t.TempDir()
	selected := filepath.Join(root, "codex")
	if err := os.Symlink(a, selected); err != nil {
		t.Fatal(err)
	}
	p := testRegistry(t, map[string]string{"pi": filepath.Join(root, "no-pi"), "codex": selected}, t.TempDir())
	statuses, err := p.ProbeProvider(ctx, "codex")
	if err != nil {
		t.Fatal(err)
	}
	physical, err := filepath.EvalSymlinks(a)
	if err != nil {
		t.Fatal(err)
	}
	if statuses.Path != physical {
		t.Errorf("probe reported a symlink instead of the executable")
	}
	retargeted := false
	r, err := p.Run(ctx, domain.RunRequest{ProviderID: "codex", SessionID: "run", CWD: t.TempDir(), Prompt: "only new input"},
		func(event domain.ProviderEvent) error {
			if event.Process == nil {
				return nil
			}
			link := selected + ".new"
			if err := os.Symlink(b, link); err != nil {
				return err
			}
			if err := os.Rename(link, selected); err != nil {
				return err
			}
			retargeted = true
			_, err := p.ProbeProvider(ctx, "codex")
			return err
		})
	if !retargeted || err != nil || r.State != domain.RunSucceeded {
		t.Fatalf("run after retarget and reprobe: retargeted=%t state=%s err=%v", retargeted, r.State, err)
	}
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		Provider struct {
			Selection struct{ ID, Path, Version, Transport string }
			Outcome   string
		}
	}
	if err := json.Unmarshal(raw, &report); err != nil {
		t.Fatal(err)
	}
	run := report.Provider
	if run.Selection.ID != "codex" || run.Selection.Path != physical || run.Selection.Version != "codex-cli 0.172.0" ||
		run.Selection.Transport != "app-server" || run.Outcome != "model_response" {
		t.Fatalf("receipt lacked the executed selection or model response: id=%q version=%q transport=%q outcome=%q matching_path=%t",
			run.Selection.ID, run.Selection.Version, run.Selection.Transport, run.Outcome, run.Selection.Path == physical)
	}
}

func TestProviderProbeDoesNotBindAnExecutableReplacedDuringHandshake(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	scratch := t.TempDir()
	t.Setenv("TMPDIR", scratch)
	replacement := fixture(t, "codex", "ok")
	script := fmt.Sprintf("#!/bin/sh\n: > \"$TMPDIR/handshake-started\"\ni=0\nwhile [ ! -e \"$TMPDIR/replaced\" ] && [ \"$i\" -lt 200 ]; do\n\tsleep 0.01\n\ti=$((i + 1))\ndone\nexec %q -test.run '^TestProviderFixture$' -- codex ok \"$@\"\n", os.Args[0])
	current := packageFixture(t, "codex", script)
	p := testRegistry(t, map[string]string{"pi": filepath.Join(t.TempDir(), "no-pi"), "codex": current}, t.TempDir())

	done := make(chan struct{})
	errCh := make(chan error, 1)
	go func() {
		defer close(done)
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			matches, err := filepath.Glob(filepath.Join(scratch, "agent-workspace-probe-*", "run", "handshake-started"))
			if err != nil {
				errCh <- err
				return
			}
			if len(matches) > 0 {
				if err := os.Rename(replacement, current); err != nil {
					errCh <- err
					return
				}
				if err := os.WriteFile(filepath.Join(filepath.Dir(matches[0]), "replaced"), nil, 0600); err != nil {
					errCh <- err
					return
				}
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		errCh <- fmt.Errorf("timed out waiting for probe handshake marker")
	}()

	got, err := p.ProbeProvider(context.Background(), "codex")
	<-done
	select {
	case replErr := <-errCh:
		t.Fatal(replErr)
	default:
	}
	if err != nil {
		t.Fatal(err)
	}
	if got.Install == domain.InstallPresent || got.Account != domain.AccountUnknown ||
		got.ObservedCapabilities != (domain.AdapterCapabilities{}) {
		t.Errorf("probe bound a replaced executable: install=%s account=%s resume=%t", got.Install, got.Account, got.ObservedCapabilities.Resume)
	}
}

func TestProviderConnectivityUsesTypedCodexTerminalErrors(t *testing.T) {
	for _, tc := range []struct{ mode, outcome, reason string }{
		{"typed-network", "model_network_failure", "Codex 报告执行失败"},
		{"typed-rate", "model_rate_limited", "模型请求被限流，请稍后重试"},
		{"typed-429", "model_rate_limited", "模型请求被限流，请稍后重试"},
		{"typed-quota", "model_quota_exhausted", "账号额度已用尽，请等待重置或切换账号"},
		{"typed-key", "model_key_spend_limited", "当前密钥已达到消费上限，请检查密钥的支出设置"},
		{"typed-project", "model_project_spend_limited", "服务商项目已达到消费上限，请检查项目预算"},
		{"typed-org", "model_organization_spend_limited", "服务商组织已达到消费上限，请联系组织管理员"},
		{"typed-gateway", "model_gateway_spend_limited", "服务商网关已达到消费上限，请联系网关管理员"},
		{"typed-local", "", "Codex 报告执行失败"},
		{"typed-model", "", "当前 Codex 账户无法使用所选模型，请选择该账户支持的模型"},
		{"typed-model-snake", "", "当前 Codex 账户无法使用所选模型，请选择该账户支持的模型"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Setenv("CODEX_HOME", t.TempDir())
			p := testRegistry(t, map[string]string{"pi": filepath.Join(t.TempDir(), "no-pi"), "codex": fixture(t, "codex", tc.mode)}, t.TempDir())
			ctx := context.Background()
			if _, err := p.ProbeProvider(ctx, "codex"); err != nil {
				t.Fatal(err)
			}
			r, err := p.Run(ctx, domain.RunRequest{ProviderID: "codex", SessionID: "run", CWD: t.TempDir(), Prompt: "only new input"}, nil)
			if err != nil || r.State != domain.RunFailed {
				t.Fatalf("terminal receipt state=%s error=%v", r.State, err)
			}
			if r.Reason != tc.reason {
				t.Fatalf("terminal reason = %q, want %q", r.Reason, tc.reason)
			}
			raw, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			var result struct {
				Provider *struct {
					Outcome string
					Trust   domain.TrustLevel
				}
			}
			if err := json.Unmarshal(raw, &result); err != nil {
				t.Fatal(err)
			}
			if result.Provider == nil {
				t.Fatalf("missing typed provider evidence, want outcome=%q", tc.outcome)
			}
			if result.Provider.Outcome != tc.outcome || result.Provider.Trust != domain.TrustedLocal {
				t.Errorf("outcome=%q trust=%s, want %q and trusted_local", result.Provider.Outcome, result.Provider.Trust, tc.outcome)
			}
		})
	}
}
