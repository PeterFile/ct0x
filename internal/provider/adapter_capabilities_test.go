package provider

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestAdapterRequiresExecutionMode(t *testing.T) {
	d := AdapterDescriptor{ID: "external", Path: "/local/program", Timeout: time.Minute, Transport: TransportNonInteractive}
	if _, err := NewAdapterDriver(d); !errors.Is(err, domain.Invalid) {
		t.Fatalf("implicit local execution: %v", err)
	}
	d.RuntimeDir = t.TempDir()
	driver, err := NewAdapterDriver(d)
	if err != nil {
		t.Fatal(err)
	}
	defer driver.Close()
	if driver.Spec().Capabilities.Direct {
		t.Fatal("isolated adapter may not fall back to host execution")
	}
	d.Transport = TransportPTY
	for _, caps := range []domain.DriverCapabilities{{Compact: true}, {Resume: true}, {Workspace: true}, {MCPToolRoute: true}, {Accounts: true}} {
		d.Capabilities = caps
		if caps.Accounts {
			d.AccountSpec = &domain.AccountSpec{HomeEnvVar: "ACCOUNT_DIR", CredentialFile: "ticket", LoginCommandTemplate: "custom login"}
		}
		if _, err := NewAdapterDriver(d); !errors.Is(err, domain.Invalid) {
			t.Errorf("manual terminal advertised member capabilities %+v: %v", caps, err)
		}
	}
}

func TestAdapterCapabilityRegistration(t *testing.T) {
	for mask := range 8 {
		t.Run(fmt.Sprintf("features-%d", mask), func(t *testing.T) {
			terminal, compact, accounts := mask&1 != 0, mask&2 != 0, mask&4 != 0
			d := AdapterDescriptor{
				ID: "custom", Path: "/local/program", Transport: TransportNonInteractive, Timeout: time.Minute,
				Capabilities:         domain.DriverCapabilities{Direct: true, Resume: true, Compact: compact, Accounts: accounts},
				ProtectedHomeEnvVars: []string{"CUSTOM_WORK"},
			}
			if terminal {
				d.Transport, d.PTYAgent = TransportPTY, true
			}
			if accounts {
				d.AccountSpec = &domain.AccountSpec{HomeEnvVar: "CUSTOM_HOME", CredentialFile: "ticket", LoginCommandTemplate: "custom login"}
			}
			driver, err := NewAdapterDriver(d)
			if err != nil {
				t.Fatal(err)
			}
			r := NewDriverRegistry()
			defer r.Close()
			if err := r.Register(driver); err != nil {
				t.Fatal(err)
			}
			_, host := driver.(TerminalHost)
			_, auth := driver.(AccountAuthChecker)
			_, compressor := driver.(SessionCompactor)
			if host != terminal || auth != accounts || compressor != compact {
				t.Fatalf("unexpected optional interfaces: terminal=%t accounts=%t compact=%t", host, auth, compressor)
			}
			d.ProtectedHomeEnvVars[0] = "OVERWRITE"
			if accounts {
				d.AccountSpec.HomeEnvVar = "OVERWRITE"
			}
			spec, ok := r.Spec(d.ID)
			if !ok || !spec.Capabilities.Direct || spec.Capabilities.OrdinaryKernel || spec.ProtectedHomeEnvVars[0] != "CUSTOM_WORK" ||
				accounts && (spec.AccountSpec.HomeEnvVar != "CUSTOM_HOME" || !slices.Contains(spec.ProtectedHomeEnvVars, "CUSTOM_HOME")) {
				t.Fatalf("driver metadata changed after registration: %+v", spec)
			}
		})
	}
}

func TestProductionAdapterRejectsInvalidCapabilities(t *testing.T) {
	const prefix = `[{"id":"custom","path":"/program","version":"one","transport":"non-interactive",`
	const account = `"account_spec":{"home_env_var":"CUSTOM_HOME","credential_file":"ticket","login_command_template":"custom login"}`
	for _, fields := range []string{
		`"accounts":true`, account, `"accounts":true,"account_spec":null`,
		`"accounts":true,"account_spec":{"home_env_var":"AW_SESSION_DIR","credential_file":"ticket","login_command_template":"custom login"}`,
		`"accounts":true,"account_spec":{"home_env_var":"HOME","credential_file":"../token","login_command_template":"custom login"}`,
		`"accounts":true,"account_spec":{"home_env_var":"HOME","credential_file":"ticket","login_command_template":"custom login","other":true}`,
		`"models":[{"id":"a"},{"id":"a"}]`, `"models":[{"id":"bad id"}]`, `"models":[{"id":"a","id":"b"}]`,
		`"protected_home_env_vars":["BAD NAME"]`, `"native_skill_dir":"../outside"`, `"env":["BAD NAME=value"]`,
		`"args":["bad\u0000argument"]`, `"compact_method":"_unsupported"`, `"direct":true,"direct":false`,
	} {
		if r, err := NewProductionRegistry(nil, t.TempDir(), prefix+fields+`}]`); !errors.Is(err, domain.Invalid) || r != nil {
			t.Errorf("invalid fields %s registered: err=%v", fields, err)
		}
	}
}

func TestProductionAdapterAccountSessions(t *testing.T) {
	binary, _ := buildProductionOfflineFixture(t)
	for _, mode := range []struct {
		direct     bool
		accountVar string
	}{{true, "AW_ACCOUNT_DIR"}, {false, "AW_ACCOUNT_DIR"}, {true, "HOME"}, {false, "HOME"}} {
		direct := mode.direct
		t.Run(fmt.Sprintf("direct=%t/%s", direct, mode.accountVar), func(t *testing.T) {
			if !direct {
				requireProductionOfflineSandbox(t)
			}
			t.Setenv("AW_ADAPTER_HOST_ONLY", "synthetic-parent")
			const id = "custom-accounts"
			config, err := json.Marshal([]map[string]any{{
				"id": id, "name": "Local Reviewer", "version": "one", "path": binary, "transport": "non-interactive",
				"args": []string{"session"}, "env": []string{"AW_TEST_OPTION=with space=ok"},
				"direct": direct, "accounts": true, "resume": true, "compact": true,
				"account_spec":     map[string]string{"home_env_var": mode.accountVar, "credential_file": "ticket", "login_command_template": "custom login"},
				"models":           []map[string]any{{"id": "local/standard", "is_default": true, "thinking_levels": []string{"balanced"}, "default_thinking_level": "balanced"}},
				"native_skill_dir": ".custom/skills", "protected_home_env_vars": []string{"CUSTOM_DATA"},
			}})
			if err != nil {
				t.Fatal(err)
			}
			root := t.TempDir()
			open := func() *DriverRegistry {
				r, err := NewProductionRegistry(nil, root, string(config))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = r.Close() })
				return r
			}
			r := open()
			ctx := t.Context()
			s, err := r.ProbeProvider(ctx, id)
			if err != nil || s.Install != domain.InstallPresent || s.DisplayName != "Local Reviewer" ||
				s.NativeSkillDir != ".custom/skills" || !slices.Equal(s.ProtectedHomeEnvVars, []string{"CUSTOM_DATA", mode.accountVar}) ||
				len(s.Models) != 1 || !s.Models[0].IsDefault || s.Models[0].DefaultThinkingLevel != "balanced" ||
				s.Capabilities.Direct != direct || r.OrdinaryKernelRun(id) == direct || !s.Capabilities.Accounts || !s.Capabilities.Resume || !s.Capabilities.Compact {
				t.Fatalf("unexpected status: %+v err=%v", s, err)
			}
			s.Models[0].ThinkingLevels[0] = "mutated"
			fresh, err := r.ProbeProvider(ctx, id)
			if err != nil || fresh.Models[0].ThinkingLevels[0] != "balanced" {
				t.Fatal("model metadata mutated")
			}
			parent, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			newAccount := func(name string) domain.RunRequest {
				home := filepath.Join(parent, name)
				if err := os.Mkdir(home, 0700); err != nil {
					t.Fatal(err)
				}
				req := domain.RunRequest{ProviderID: id, AccountID: domain.ID(name), AccountHome: home, AccountRevision: 1, SessionID: "platform", CWD: t.TempDir(),
					ClaimToken: "synthetic-private-claim", Prompt: "create", Model: "local/standard", ThinkingLevel: "balanced"}
				if r.AccountAuthPresent(ctx, id, home) {
					t.Fatal("missing credential accepted")
				}
				if err := os.WriteFile(filepath.Join(home, "ticket"), []byte(name), 0600); err != nil {
					t.Fatal(err)
				}
				return req
			}
			first, second := newAccount("first"), newAccount("second")
			ignore := func(domain.ProviderEvent) error { return nil }
			run := func(req domain.RunRequest, want string) {
				t.Helper()
				got, err := r.Run(ctx, req, ignore)
				trust := domain.ProviderSandbox
				if direct {
					trust = domain.TrustedLocal
				}
				if err != nil || got.State != domain.RunSucceeded || got.NativeSessionID != "saved" || got.Text != want || got.Provider == nil || got.Provider.Trust != trust {
					t.Fatalf("account %s, revision %d, prompt %s: state=%s answer=%q err=%v", req.AccountID, req.AccountRevision, req.Prompt, got.State, got.Text, err)
				}
				if state, err := r.Inspect(ctx, id, got.Process); err != nil || state != domain.ProcessAbsent {
					t.Fatalf("process not released: %s %v", state, err)
				}
			}
			run(first, "first-created")
			run(second, "second-created")
			revised := first
			revised.AccountRevision++
			run(revised, "first-created")
			other := first
			other.SessionID = "another"
			run(other, "first-created")
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
			r = open()
			first.Prompt, first.NativeSessionID = "resume", "saved"
			second.Prompt, second.NativeSessionID = "resume", "saved"
			run(first, "first")
			got, err := r.Compact(ctx, first)
			if err != nil || got.State != domain.CompactionCompleted || got.NativeSessionID != "saved" {
				t.Fatalf("compaction: %+v %v", got, err)
			}
			run(first, "first-compacted")
			run(second, "second")
			if _, err := os.Stat(filepath.Join(first.AccountHome, "saved")); !os.IsNotExist(err) {
				t.Fatal("session history shared the credential directory")
			}
			if _, err := os.Stat(filepath.Join(first.CWD, "saved")); !os.IsNotExist(err) {
				t.Fatal("private session persisted in workspace")
			}
			wrong := first
			wrong.AccountID = second.AccountID
			if got, err := r.Run(ctx, wrong, ignore); !errors.Is(err, domain.PreconditionFailed) || got.Process.PID != 0 {
				t.Fatal("account mismatch started a process")
			}
			link := filepath.Join(first.AccountHome, "ticket")
			if err := os.Remove(link); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(second.AccountHome, "ticket"), link); err != nil {
				t.Fatal(err)
			}
			if got, err := r.Compact(ctx, first); !errors.Is(err, domain.PreconditionFailed) || got.Process.PID != 0 {
				t.Fatal("linked credential started a process")
			}
		})
	}
}
