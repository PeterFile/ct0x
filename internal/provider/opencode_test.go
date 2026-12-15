package provider

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"slices"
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

func TestOpenCodeHostConfig(t *testing.T) {
	t.Run("db-presence-is-not-a-login", func(t *testing.T) {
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

		hostCfg := inspectOpenCodeCredentials("")
		if !hostCfg.hasHostDB || hostCfg.hasAuthJSON || hostCfg.hasConfigAuth || hostCfg.hasEnvAuth {
			t.Fatalf("unexpected coupled cfg: %+v", hostCfg)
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

		hostCfg := inspectOpenCodeCredentials("")
		if !hostCfg.hasAuthJSON || !hostCfg.hasConfigAuth || !hostCfg.hasEnvAuth {
			t.Fatalf("unexpected zero-copy hostCfg: %+v", hostCfg)
		}
		if hostCfg.loopbackTarget == nil || hostCfg.loopbackTarget.String() != "http://127.0.0.1:3425/v1" ||
			hostCfg.httpProviderKey != "magpie" || hostCfg.httpTopKey != "providers" || hostCfg.httpNestedKey != "settings" {
			t.Fatalf("loopback parsed wrong: %+v", hostCfg)
		}
		if !slices.Contains(hostCfg.httpsHosts, "api.openai.com:443") || !slices.Contains(hostCfg.httpsHosts, "models.example.com:443") {
			t.Fatalf("missing httpsHosts: %v", hostCfg.httpsHosts)
		}
		if hostCfg.modelContextLimits["magpie/group/deepseek"] != 65536 {
			t.Fatalf("context limit mismatch: %+v", hostCfg.modelContextLimits)
		}

	})
}
