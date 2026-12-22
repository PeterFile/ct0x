package provider

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestOpenCodeProbeRequiresNativeEvidence(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_DATA_HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	if err := os.Mkdir(filepath.Join(dir, "opencode"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "opencode", "auth.json"), []byte(`{"openai":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	status := domain.ProviderStatus{Version: "99.0.0"}
	newOpenCodeDriver(nil, dir).probeOpenCode(t.Context(), filepath.Join(dir, "missing"), nil, &status)
	if status.Account != domain.AccountUnknown || status.ObservedCapabilities.Resume || status.MCPToolRoute {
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
		t.Setenv("OPENCODE_CONFIG_CONTENT", "")
		t.Setenv("OPENCODE_CONFIG", "")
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
		if openCodeConfiguredModels().usesConfiguredModel() {
			t.Fatal("数据库不能证明模型可用")
		}
		afterBytes, err := os.ReadFile(dbPath)
		if err != nil || sha256.Sum256(afterBytes) != beforeSum {
			t.Fatalf("opencode.db mutated or unreadable: err=%v", err)
		}
	})

	t.Run("auth-json-and-config-json-and-env-zero-copy-overlay", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("OPENCODE_CONFIG_CONTENT", "")
		t.Setenv("OPENCODE_CONFIG", "")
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
			"model": "gateway/group/deepseek",
			"providers": {
				"gateway": {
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

		cfg := openCodeConfiguredModels()
		if !cfg.usesConfiguredModel() || !cfg.matchesConfiguredModel("gateway/group/deepseek") {
			t.Fatal("未识别原生模型")
		}
		t.Setenv("OPENCODE_CONFIG_CONTENT", `{"model":"private/chat","provider":{"private":{"options":{"baseURL":"http://gateway.example/v2"}}}}`)
		if cfg := openCodeConfiguredModels(); !cfg.usesConfiguredModel() || !cfg.matchesConfiguredModel("private/chat") {
			t.Fatal("没有采用用户指定的配置")
		}
		if raw, err := os.ReadFile(cfgFile); err != nil || string(raw) != cfgJSON {
			t.Fatal("修改了用户配置")
		}
	})
}

func TestOpenCodeExecutionPreservesNativeEnvironment(t *testing.T) {
	for _, key := range []string{"OPENCODE_DISABLE_AUTOUPDATE", "OPENCODE_DISABLE_MODELS_FETCH", "OPENCODE_CONFIG", "OPENCODE_CONFIG_CONTENT"} {
		t.Setenv(key, "user-choice")
		cmd := openCodeCommand("/bin/echo", t.TempDir(), "acp")
		var got string
		for _, value := range cmd.Env {
			if strings.HasPrefix(value, key+"=") {
				got = value
			}
		}
		if got != key+"=user-choice" {
			t.Fatalf("覆盖了 %s", key)
		}
	}
}
