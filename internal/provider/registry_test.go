package provider

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func testRegistry(t testing.TB, paths map[string]string, dir string) *DriverRegistry {
	t.Helper()
	r, err := NewProductionRegistry(paths, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	return r
}

func addTestAdapter(t testing.TB, r *DriverRegistry, d AdapterDescriptor) {
	t.Helper()
	d.Capabilities.Direct = true
	driver, err := NewAdapterDriver(d)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Register(driver); err != nil {
		t.Fatal(err)
	}
}

func TestRegistryRejectsDuplicateProviderIDsWithoutProbing(t *testing.T) {
	root := discoveryHome(t)
	marker := filepath.Join(root, "started")
	path := filepath.Join(root, "descriptor")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n: > "+marker+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	r := testRegistry(t, nil, root)
	for _, spec := range r.Specs() {
		driver, err := NewAdapterDriver(AdapterDescriptor{Capabilities: domain.DriverCapabilities{Direct: true}, ID: spec.ID, Path: path, Transport: TransportACP, Timeout: time.Second})
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Register(driver); !errors.Is(err, domain.Conflict) {
			t.Fatalf("duplicate %s: %v", spec.ID, err)
		}
		if current, ok := r.Spec(spec.ID); !ok || current.DisplayName != spec.DisplayName {
			t.Fatal("registration replaced an existing driver")
		}
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("registration launched the program: %v", err)
	}
}

func TestDriverRegistryRejectsInvalidExecutablePath(t *testing.T) {
	for _, path := range []string{"", "relative", "/bin/bad\x00name"} {
		if _, err := NewAdapterDriver(AdapterDescriptor{Capabilities: domain.DriverCapabilities{Direct: true}, ID: "other", Path: path, Transport: TransportACP, Timeout: time.Second}); !errors.Is(err, domain.Invalid) {
			t.Fatalf("accepted malformed executable path %q: %v", path, err)
		}
	}
}

func TestRegistryGatesLaunchForSelectedRoute(t *testing.T) {
	root := t.TempDir()
	r := testRegistry(t, nil, root)
	for _, transport := range []AdapterTransport{TransportACP, TransportNonInteractive} {
		id := "offline-" + string(transport)
		addTestAdapter(t, r, AdapterDescriptor{ID: id, Path: filepath.Join(root, id), Transport: transport, Timeout: time.Second})
	}
	for _, id := range []string{"pi", "codex", "claude", "opencode", "offline-acp", "offline-non-interactive", "unregistered"} {
		if r.GatesLaunch(id) != (id != "unregistered") {
			t.Errorf("unexpected launch gate for %s", id)
		}
	}
}

func TestRetiredNativeExecutionRejectsWorktreeVolume(t *testing.T) {
	root := t.TempDir()
	registry := testRegistry(t, nil, root)
	addTestAdapter(t, registry, AdapterDescriptor{ID: "offline-acp", Path: filepath.Join(root, "acp"), Transport: TransportACP, Timeout: time.Second})
	for _, id := range []string{"codex", "pi", "offline-acp", "unregistered"} {
		assertRetiredLaunchRejected(t, registry, domain.RunRequest{ProviderID: id, SessionID: "fixture", ClaimToken: "fixture", Prompt: "test", CWD: root, WorktreeVolume: &domain.WorktreeVolumeExecution{WritableRoot: root}})
	}
}

type contractDriver struct {
	spec   domain.DriverSpec
	closed int
}

func (d *contractDriver) Spec() DriverSpec { return d.spec }
func (d *contractDriver) Probe(context.Context) (domain.ProviderStatus, error) {
	return domain.ProviderStatus{Install: domain.InstallPresent, Account: domain.AccountNotRequired, MCPToolRoute: true}, nil
}
func (d *contractDriver) Run(_ context.Context, req domain.RunRequest, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	if event != nil {
		if err := event(domain.ProviderEvent{Activity: &domain.ProviderActivity{Text: req.MCPToken, Tool: &domain.ProviderToolActivity{LiveToolDetails: domain.LiveToolDetails{Name: req.MCPToken, Summary: req.MCPToken}}}}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
	}
	return domain.ExecutionReceipt{State: domain.RunFailed, Text: "answer " + req.MCPToken, Reason: req.MCPToken, Tools: []domain.LiveToolActivity{{LiveToolDetails: domain.LiveToolDetails{Summary: req.MCPToken}}}}, domain.Problem{Code: domain.Conflict, Message: "conflict " + req.MCPToken}
}
func (d *contractDriver) Inspect(context.Context, domain.ProcessIdentity) (domain.ProcessState, error) {
	return domain.ProcessAbsent, nil
}
func (d *contractDriver) Cancel(context.Context, domain.ProcessIdentity, string) error {
	return domain.Unavailable
}
func (d *contractDriver) Close() error { d.closed++; return nil }

type quotaContractDriver struct{ *contractDriver }

func (quotaContractDriver) ReadQuota(context.Context, string) (domain.AccountQuota, error) {
	return domain.AccountQuota{Status: "ok"}, nil
}

func TestDriverRegistryRejectsInconsistentDeclarationsAtStartup(t *testing.T) {
	base := DriverSpec{ID: "custom", DisplayName: "外部", Transport: "acp"}
	account := domain.AccountSpec{HomeEnvVar: "CUSTOM_HOME", CredentialFile: "token.json", LoginCommandTemplate: "custom login"}
	r := NewDriverRegistry()
	var typedNil *contractDriver
	for _, v := range []AgentDriver{nil, typedNil, quotaContractDriver{&contractDriver{spec: base}}} {
		if err := r.Register(v); !errors.Is(err, domain.Invalid) {
			t.Fatalf("accepted inconsistent driver %T: %v", v, err)
		}
	}
	for _, tc := range []struct {
		name      string
		configure func(*DriverSpec)
	}{
		{"id", func(s *DriverSpec) { s.ID = "bad/path" }},
		{"name", func(s *DriverSpec) { s.DisplayName = " " }},
		{"transport", func(s *DriverSpec) { s.Transport = "" }},
		{"compact", func(s *DriverSpec) { s.Capabilities.Compact = true }},
		{"steer", func(s *DriverSpec) { s.Capabilities.Steer = true }},
		{"auth", func(s *DriverSpec) { s.Capabilities.Accounts = true; s.AccountSpec = &account }},
		{"account without metadata", func(s *DriverSpec) { s.Capabilities.Accounts = true }},
		{"metadata without accounts", func(s *DriverSpec) { s.AccountSpec = &account }},
		{"quota", func(s *DriverSpec) { s.Capabilities.Quota = true }},
		{"subscription without quota", func(s *DriverSpec) { s.Capabilities.SubscriptionModels = true }},
		{"selector", func(s *DriverSpec) { s.Capabilities.BinarySelection = true }},
		{"connection", func(s *DriverSpec) { s.Capabilities.ConnectionConfig = true }},
		{"machine model", func(s *DriverSpec) { s.Capabilities.MachineModel = true }},
		{"pty without terminal", func(s *DriverSpec) { s.Transport = domain.TerminalTransport }},
		{"terminal", func(s *DriverSpec) { s.Capabilities.Terminal = true }},
		{"pty without host", func(s *DriverSpec) { s.Transport = domain.TerminalTransport; s.Capabilities.Terminal = true }},
		{"kernel without gate", func(s *DriverSpec) { s.Capabilities.OrdinaryKernel = true }},
		{"escaping skill directory", func(s *DriverSpec) { s.NativeSkillDir = "../skills" }},
		{"absolute skill directory", func(s *DriverSpec) { s.NativeSkillDir = "/var/private" }},
		{"home variable", func(s *DriverSpec) { s.ProtectedHomeEnvVars = []string{"HOME=other"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := base
			tc.configure(&spec)
			if err := r.Register(&contractDriver{spec: spec}); !errors.Is(err, domain.Invalid) {
				t.Fatalf("accepted invalid registration: %v", err)
			}
		})
	}
	if len(r.Specs()) != 0 {
		t.Fatal("failed registration left a visible driver")
	}
	if err := r.Register(&contractDriver{spec: base}); err != nil {
		t.Fatal(err)
	}
}

type accountContractDriver struct{ *contractDriver }

func (accountContractDriver) AccountAuthPresent(context.Context, string) bool { return true }

func TestDriverRegistryValidatesAccountMetadataAndFreezesSpec(t *testing.T) {
	spec := DriverSpec{ID: "third-party", DisplayName: "外部助手", Transport: "custom", Capabilities: domain.DriverCapabilities{Accounts: true},
		AccountSpec:    &domain.AccountSpec{HomeEnvVar: "TEST_HOME", CredentialFile: "session.json", LoginCommandTemplate: "sign-in"},
		NativeSkillDir: ".config/skills", ProtectedHomeEnvVars: []string{"TEST_HOME"}, SearchAliases: []string{"helper"}}
	r := NewDriverRegistry()
	for _, tc := range []struct {
		name      string
		configure func(*DriverSpec)
	}{
		{"nil", func(s *DriverSpec) { s.AccountSpec = nil }},
		{"variable", func(s *DriverSpec) { s.AccountSpec.HomeEnvVar = "BAD NAME" }},
		{"empty credentials", func(s *DriverSpec) { s.AccountSpec.CredentialFile = "" }},
		{"path", func(s *DriverSpec) { s.AccountSpec.CredentialFile = "../profile" }},
		{"login", func(s *DriverSpec) { s.AccountSpec.LoginCommandTemplate = " " }},
		{"undeclared", func(s *DriverSpec) { s.AccountSpec = nil; s.Capabilities.Accounts = false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			invalid := spec.Clone()
			tc.configure(&invalid)
			if err := r.Register(accountContractDriver{&contractDriver{spec: invalid}}); !errors.Is(err, domain.Invalid) {
				t.Fatalf("malformed account metadata: %v", err)
			}
		})
	}
	d := accountContractDriver{&contractDriver{spec: spec.Clone()}}
	if err := r.Register(d); err != nil {
		t.Fatal(err)
	}
	d.spec.AccountSpec.CredentialFile = "changed"
	d.spec.ProtectedHomeEnvVars[0] = "CHANGED"
	d.spec.SearchAliases[0] = "changed"
	exposed, _ := r.Spec(spec.ID)
	exposed.AccountSpec.LoginCommandTemplate = "changed"
	r.Specs()[0].ProtectedHomeEnvVars[0] = "CHANGED"
	s, err := r.ProbeProvider(t.Context(), spec.ID)
	if err != nil || !reflect.DeepEqual(s.DriverSpec, spec) || s.MCPToolRoute {
		t.Fatalf("unexpected status: %+v %v", s, err)
	}
	s.AccountSpec.HomeEnvVar = "CHANGED"
	if got, _ := r.Spec(spec.ID); !reflect.DeepEqual(got, spec) {
		t.Fatalf("mutable catalog: %+v", got)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil || d.closed != 1 {
		t.Fatalf("closed %d times: %v", d.closed, err)
	}
	if _, err := r.Probe(t.Context()); !errors.Is(err, domain.Unavailable) {
		t.Fatalf("probe after close: %v", err)
	}
	if _, err := r.Run(t.Context(), domain.RunRequest{ProviderID: spec.ID}, nil); !errors.Is(err, domain.Unavailable) {
		t.Fatalf("run after close: %v", err)
	}
	if err := r.Register(d); !errors.Is(err, domain.Unavailable) {
		t.Fatalf("registration after close: %v", err)
	}
}

func TestDriverRegistryRedactsTokenInEventsAndResults(t *testing.T) {
	r := NewDriverRegistry()
	d := &contractDriver{spec: DriverSpec{ID: "custom", DisplayName: "外部", Transport: "external", Capabilities: domain.DriverCapabilities{MCPToolRoute: true}}}
	if err := r.Register(d); err != nil {
		t.Fatal(err)
	}
	req := domain.RunRequest{ProviderID: d.spec.ID, SessionID: "test", Prompt: "hello", CWD: t.TempDir(), MCPURL: fixtureMCPURL, MCPToken: fixtureClaim, ClaimToken: fixtureClaim}
	seen := false
	out, err := r.Run(t.Context(), req, func(e domain.ProviderEvent) error {
		seen = true
		if strings.Contains(e.Activity.Text+e.Activity.Tool.Name+e.Activity.Tool.Summary, req.MCPToken) {
			t.Fatal("token in activity")
		}
		return nil
	})
	if !seen || !errors.Is(err, domain.Conflict) || len(out.Tools) != 1 || !strings.Contains(out.Text, "[已脱敏]") || strings.Contains(out.Text+out.Reason+out.Tools[0].Summary+err.Error(), req.MCPToken) {
		t.Fatal("token exposed or error identity lost")
	}
}
