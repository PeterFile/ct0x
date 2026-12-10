package provider

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestOpenCodeProbeRequiresNativeEvidence(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_DATA_HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	for _, source := range openCodeEnvProviderHosts {
		t.Setenv(source.envVar, "")
	}
	if err := os.Mkdir(filepath.Join(dir, "opencode"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "opencode", "auth.json"), []byte(`{"openai":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	status := domain.ProviderStatus{Version: "99.0.0"}
	(&Provider{}).probeOpenCode(t.Context(), filepath.Join(dir, "missing"), nil, &status)
	if status.Account != domain.AccountUnknown || status.Capabilities.Resume || status.MCPToolRoute {
		t.Fatalf("metadata alone advertised native readiness: %+v", status)
	}
}

func TestOpenCodeAccountStatusUsesNativeConnections(t *testing.T) {
	for _, tc := range []struct {
		body string
		want domain.AccountState
	}{
		{`{}`, domain.AccountUnknown},
		{`null`, domain.AccountUnknown},
		{`[]`, domain.AccountLoggedOut},
		{`[{"id":"fixture","connections":[{}]}]`, domain.AccountLoggedOut},
		{`[{"id":"fixture","connections":[{"type":"credential"}]}]`, domain.AccountLoggedIn},
		{`[{"id":"fixture","connections":[{"type":"env"}]}]`, domain.AccountLoggedIn},
	} {
		if got := openCodeAccountStatus([]byte(tc.body)); got != tc.want {
			t.Errorf("native observation %s: got %s, want %s", tc.body, got, tc.want)
		}
	}
}

func TestOpenCodeCredentialsZeroCopyAndDBCoupling(t *testing.T) {
	t.Run("db-coupled-only-refuses-zero-copy", func(t *testing.T) {
		home := t.TempDir()
		dataHome := filepath.Join(home, "data")
		cfgHome := filepath.Join(home, "cfg")
		dbDir := filepath.Join(dataHome, "opencode")
		if err := os.MkdirAll(dbDir, 0700); err != nil {
			t.Fatal(err)
		}
		dbPath := filepath.Join(dbDir, "opencode.db")
		dbBytes := []byte("synthetic-sqlite-opencode-db-do-not-copy")
		if err := os.WriteFile(dbPath, dbBytes, 0600); err != nil {
			t.Fatal(err)
		}
		beforeSum := sha256.Sum256(dbBytes)

		t.Setenv("HOME", home)
		t.Setenv("XDG_DATA_HOME", dataHome)
		t.Setenv("XDG_CONFIG_HOME", cfgHome)
		for _, entry := range openCodeEnvProviderHosts {
			t.Setenv(entry.envVar, "")
		}

		hostCfg := inspectOpenCodeCredentials()
		if !hostCfg.hasHostDB || !hostCfg.dbCoupledOnly || hostCfg.hasAuthJSON || hostCfg.hasConfigAuth || hostCfg.hasEnvAuth {
			t.Fatalf("unexpected coupled cfg: %+v", hostCfg)
		}

		p := New("", "", t.TempDir())
		rt := t.TempDir()
		bin := filepath.Join(rt, "opencode")
		if err := os.WriteFile(bin, []byte("#!/bin/sh\necho 2.4.1\n"), 0700); err != nil {
			t.Fatal(err)
		}
		stat, err := executableStat(bin)
		if err != nil {
			t.Fatal(err)
		}
		binding := &executableBinding{
			selection: domain.ProviderSelection{ID: "opencode", Path: bin, Version: "2.4.1", Transport: openCodeTransport(), ExecutableIdentity: "synthetic"},
			files:     []executableFile{stat},
		}
		receipt, err := p.executeOpenCode(t.Context(), binding.selection, binding, domain.RunRequest{
			ProviderID: "opencode",
			SessionID:  "s-coupled",
			ClaimToken: "c-coupled",
			CWD:        home,
			Prompt:     "test",
		}, func(domain.ProviderEvent) error { return nil }, false)
		if receipt.State != domain.RunNotStarted || receipt.Reason != openCodeDBCoupledMessage || !errors.Is(err, domain.Unavailable) {
			t.Fatalf("coupled executeOpenCode = %+v, err = %v", receipt, err)
		}

		afterBytes, err := os.ReadFile(dbPath)
		if err != nil || sha256.Sum256(afterBytes) != beforeSum {
			t.Fatalf("opencode.db mutated or unreadable: err=%v", err)
		}
	})

	t.Run("auth-json-and-config-json-and-env-zero-copy-overlay", func(t *testing.T) {
		home := t.TempDir()
		dataHome := filepath.Join(home, "data")
		cfgHome := filepath.Join(home, "cfg")
		if err := os.MkdirAll(filepath.Join(dataHome, "opencode"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(cfgHome, "opencode"), 0700); err != nil {
			t.Fatal(err)
		}
		authFile := filepath.Join(dataHome, "opencode", "auth.json")
		if err := os.WriteFile(authFile, []byte(`{"openai":{"type":"api","key":"sk-do-not-copy"}}`), 0600); err != nil {
			t.Fatal(err)
		}
		cfgFile := filepath.Join(cfgHome, "opencode", "opencode.json")
		cfgJSON := `{
			"model": "magpie/group/deepseek",
			"providers": {
				"magpie": {
					"settings": {
						"apiKey": "sk-config-secret-stay-ro",
						"baseURL": "http://127.0.0.1:3425/v1"
					},
					"models": {
						"group/deepseek": {"limit": {"context": 65536}}
					}
				}
			},
			"provider": {
				"custom-https": {
					"options": {
						"baseURL": "https://models.example.com/v1"
					}
				}
			}
		}`
		if err := os.WriteFile(cfgFile, []byte(cfgJSON), 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("HOME", home)
		t.Setenv("XDG_DATA_HOME", dataHome)
		t.Setenv("XDG_CONFIG_HOME", cfgHome)
		t.Setenv("OPENAI_API_KEY", "sk-env-secret")

		hostCfg := inspectOpenCodeCredentials()
		if !hostCfg.hasAuthJSON || !hostCfg.hasConfigAuth || !hostCfg.hasEnvAuth || hostCfg.dbCoupledOnly {
			t.Fatalf("unexpected zero-copy hostCfg: %+v", hostCfg)
		}
		if hostCfg.loopbackTarget == nil || hostCfg.loopbackTarget.String() != "http://127.0.0.1:3425/v1" ||
			hostCfg.loopbackProviderKey != "magpie" || hostCfg.loopbackTopKey != "providers" || hostCfg.loopbackNestedKey != "settings" {
			t.Fatalf("loopback parsed wrong: %+v", hostCfg)
		}
		if !slices.Contains(hostCfg.httpsHosts, "api.openai.com:443") || !slices.Contains(hostCfg.httpsHosts, "models.example.com:443") {
			t.Fatalf("missing httpsHosts: %v", hostCfg.httpsHosts)
		}
		if hostCfg.modelContextLimits["magpie/group/deepseek"] != 65536 {
			t.Fatalf("context limit mismatch: %+v", hostCfg.modelContextLimits)
		}

		overlay, err := buildOpenCodeConfigOverlay(hostCfg, "127.0.0.1:50001", domain.RunRequest{
			MCPURL:   "http://127.0.0.1:7310" + domain.MemberMCPPath,
			MCPToken: "secret-mcp-token-never-in-json",
		}, "/tmp/system.md")
		if err != nil {
			t.Fatal(err)
		}
		overlayStr := string(overlay)
		for _, secret := range []string{"sk-do-not-copy", "sk-config-secret-stay-ro", "sk-env-secret", "secret-mcp-token-never-in-json"} {
			if strings.Contains(overlayStr, secret) {
				t.Fatalf("overlay leaked secret %q: %s", secret, overlayStr)
			}
		}
		if !strings.Contains(overlayStr, "http://127.0.0.1:50001/v1") || !strings.Contains(overlayStr, "{env:AW_OPENCODE_MCP_TOKEN}") {
			t.Fatalf("overlay missing proxy rewrite or env token placeholder: %s", overlayStr)
		}
	})
}

func TestOpenCodeNDJSONAccumulator(t *testing.T) {
	var acceptedSession string
	var phases []domain.LivePhase
	var toolStates []domain.LiveToolState
	sink := activitySink{
		token: "mcp-tok",
		event: func(e domain.ProviderEvent) error {
			if e.Activity != nil {
				if e.Activity.Phase != "" {
					phases = append(phases, e.Activity.Phase)
				}
				if e.Activity.Tool != nil {
					toolStates = append(toolStates, e.Activity.Tool.State)
				}
			}
			return nil
		},
	}
	acc := openCodeEventAccumulator{
		hasClaim:      func(s string) bool { return strings.Contains(s, "claim-secret") },
		activity:      &sink,
		generation:    "gen-oc-1",
		defaultModel:  "magpie/group/deepseek",
		contextLimits: map[string]int64{"magpie/group/deepseek": 32768},
		accept: func(id string) error {
			acceptedSession = id
			return nil
		},
	}
	for _, line := range []string{
		`{"type":"step_start","sessionID":"ses_abc123","part":{"type":"step-start"}}`,
		`{"type":"tool_use","sessionID":"ses_abc123","part":{"callID":"c1","tool":"bash","state":{"status":"running","input":{"command":"ls"}}}}`,
		`{"type":"tool_use","sessionID":"ses_abc123","part":{"callID":"c1","tool":"bash","state":{"status":"completed"}}}`,
		`{"type":"text","sessionID":"ses_abc123","part":{"type":"text","text":"已完成修改"}}`,
		`{"type":"step_finish","sessionID":"ses_abc123","part":{"reason":"stop","tokens":{"input":30,"output":7,"reasoning":3,"cache":{"read":5,"write":2}}}}`,
	} {
		if err := acc.apply(json.RawMessage(line)); err != nil {
			t.Fatalf("apply(%s) error = %v", line, err)
		}
	}
	if acceptedSession != "ses_abc123" || acc.text.String() != "已完成修改" || !acc.finishedStop {
		t.Fatalf("acc state = session=%q text=%q stop=%t", acceptedSession, acc.text.String(), acc.finishedStop)
	}
	if acc.usage == nil || acc.usage.InputTokens != 37 || acc.usage.CacheReadTokens != 5 || acc.usage.OutputTokens != 10 {
		t.Fatalf("usage = %+v", acc.usage)
	}
	if acc.contextWindow == nil || acc.contextWindow.WindowTokens != 32768 ||
		acc.contextWindow.LatestTokens == nil || *acc.contextWindow.LatestTokens != 37 {
		t.Fatalf("contextWindow = %+v", acc.contextWindow)
	}
	if !slices.Equal(toolStates, []domain.LiveToolState{domain.LiveToolRunning, domain.LiveToolSucceeded}) ||
		!slices.Equal(phases, []domain.LivePhase{domain.LiveWorking, domain.LiveWorking, domain.LiveResponding}) {
		t.Fatalf("phases=%v toolStates=%v", phases, toolStates)
	}

	errAcc := openCodeEventAccumulator{}
	if err := errAcc.apply(json.RawMessage(`{"type":"error","error":{"message":"upstream unreachable"}}`)); err != nil {
		t.Fatal(err)
	}
	if errAcc.failReason != "upstream unreachable" {
		t.Fatalf("failReason = %q", errAcc.failReason)
	}
}
