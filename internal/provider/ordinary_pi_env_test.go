//go:build darwin || linux

package provider

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
)

func TestPiNativeOrdinaryModelEnvironment(t *testing.T) {
	if args := flag.Args(); len(args) == 1 && args[0] == "ordinary-pi-environment" {
		if os.Getenv("OPENAI_API_KEY") != "synthetic-openai" || os.Getenv("AW_PI_FIXTURE_API_KEY") != "synthetic-configured" ||
			os.Getenv("AW_PI_UNBRACED_FIXTURE") != "synthetic-unbraced" {
			t.Fatal("selected environment did not reach the sandboxed process")
		}
		for _, name := range []string{"ANTHROPIC_API_KEY", "AW_OTHER_MODEL_FIXTURE", "AW_AMBIENT_FIXTURE", "AW_PLAIN_FIXTURE", "BASH_ENV"} {
			if _, exists := os.LookupEnv(name); exists {
				t.Errorf("sandboxed process received %s", name)
			}
		}
		return
	}
	requireProductionOfflineSandbox(t)
	t.Setenv("OPENAI_API_KEY", "synthetic-openai")
	t.Setenv("AW_PI_FIXTURE_API_KEY", "synthetic-configured")
	t.Setenv("AW_PI_UNBRACED_FIXTURE", "synthetic-unbraced")
	t.Setenv("ANTHROPIC_API_KEY", "synthetic-unrelated-provider")
	t.Setenv("AW_OTHER_MODEL_FIXTURE", "synthetic-unrelated-model")
	t.Setenv("AW_AMBIENT_FIXTURE", "synthetic-unrelated-environment")
	t.Setenv("AW_PLAIN_FIXTURE", "synthetic-resembles-variable")
	t.Setenv("BASH_ENV", "synthetic-disallowed-setting")
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	launch := ordinaryPiAuthFixture(t, program, domain.PiModel{Provider: "openai", Model: "gpt-4o"},
		[]string{"-test.run=^TestPiNativeOrdinaryModelEnvironment$", "--", "ordinary-pi-environment"},
		`{"providers":{"openai":{"headers":{"X-Auth":"Bearer ${AW_PI_FIXTURE_API_KEY}","X-Unbraced":"$AW_PI_UNBRACED_FIXTURE",
			"X-Escaped":"$$AW_AMBIENT_FIXTURE","X-Plain":"AW_PLAIN_FIXTURE","X-Invalid":"$BASH_ENV"},
			"modelOverrides":{"other":{"headers":{"X-Other":"$AW_OTHER_MODEL_FIXTURE"}}}}}}`, "")
	if err := launch.command.Run(); err != nil {
		t.Fatal(err)
	}
}

func TestPiNativeOrdinaryAuthCheck(t *testing.T) {
	program := os.Getenv("AW_TEST_NATIVE_PI_BINARY")
	if program == "" {
		t.Skip("set AW_TEST_NATIVE_PI_BINARY to run against installed Pi")
	}
	requireProductionOfflineSandbox(t)
	t.Setenv("OPENAI_API_KEY", "synthetic-openai")
	t.Setenv("AW_PI_FIXTURE_API_KEY", "synthetic-custom")
	type result struct{ Provider, Status, AuthType string }
	for _, c := range []struct {
		name, provider, model, config, auth string
	}{
		{"provider_environment", "openai", "gpt-4o", "", ""},
		{"configured_environment", "fixture", "synthetic-model",
			`{"providers":{"fixture":{"baseUrl":"https://example.invalid/v1","api":"openai-completions","apiKey":"${AW_PI_FIXTURE_API_KEY}","models":[{"id":"synthetic-model"}]}}}`, ""},
		{"file", "fixture", "synthetic-model",
			`{"providers":{"fixture":{"baseUrl":"https://example.invalid/v1","api":"openai-completions","models":[{"id":"synthetic-model"}]}}}`,
			`{"fixture":{"type":"api_key","key":"synthetic-file-account"}}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			model := domain.PiModel{Provider: c.provider, Model: c.model}
			args := []string{"auth", "check", "--provider", model.Provider, "--model", model.Model, "--json", "--no-refresh"}
			launch := ordinaryPiAuthFixture(t, program, model, args, c.config, c.auth)
			output, err := launch.command.Output()
			var got result
			if err != nil || json.Unmarshal(output, &got) != nil || got != (result{c.provider, "ready", "api_key"}) {
				t.Fatalf("ordinary native auth check: provider=%s status=%s type=%s exit=%v", got.Provider, got.Status, got.AuthType, err)
			}
			t.Logf("ordinary native auth check: provider=%s status=%s type=%s", got.Provider, got.Status, got.AuthType)
		})
	}
}

func ordinaryPiAuthFixture(t *testing.T, program string, model domain.PiModel, args []string, config, auth string) *ordinaryPiControl {
	t.Helper()
	program = canonicalPath(program)
	binding := inspectExecutable("pi", program)
	if binding == nil {
		t.Fatal("fixture executable has no verifiable identity")
	}
	work, dir, session := canonicalPath(t.TempDir()), canonicalPath(t.TempDir()), canonicalPath(t.TempDir())
	home := filepath.Join(dir, "profile")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	spec := ordinaryPiSpec{dir: dir, home: home, sessionDir: session, model: model, extension: filepath.Join(dir, "fixture.mjs")}
	fixtures := map[string]string{filepath.Join(home, "mcp.json"): "{}", spec.extension: "export {}"}
	if config != "" {
		path := filepath.Join(home, "models.json")
		fixtures[path] = config
		spec.protected = append(spec.protected, path)
	}
	if auth != "" {
		spec.auth = filepath.Join(home, "auth.json")
		spec.protected = append(spec.protected, spec.auth)
		fixtures[spec.auth] = auth
	}
	for path, value := range fixtures {
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	launch, err := prepareOrdinaryPi(t.Context(), binding, domain.RunRequest{CWD: work}, args, spec, nativePiOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(launch.close)
	return launch
}
