package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

func TestConfiguredPathsAreDiscoveredAndProbedOutsidePATH(t *testing.T) {
	root := filepath.Join(discoveryHome(t), "selected")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	paths := make(map[string]string)
	for _, id := range []string{"pi", "codex", "claude", "opencode"} {
		path := filepath.Join(root, id)
		if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
			t.Fatal(err)
		}
		paths[id] = path
	}
	p := New(paths, t.TempDir())
	defer p.Close()
	groups, err := p.ProviderInstallations(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	statuses, err := p.Probe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for id, path := range paths {
		if !slices.ContainsFunc(groups, func(group domain.ProviderInstallations) bool {
			return group.ID == id && group.ConfiguredPath == path && len(group.Candidates) > 0 && group.Candidates[0].Path == path
		}) {
			t.Errorf("%s omitted its configured installation: %+v", id, groups)
		}
		if !slices.ContainsFunc(statuses, func(status domain.ProviderStatus) bool {
			return status.ID == id && status.Path == path && status.Install == domain.InstallIncompatible
		}) {
			t.Errorf("%s did not probe the configured binary: %+v", id, statuses)
		}
	}
}

func TestProductionRegistryRejectsUnregisteredPath(t *testing.T) {
	root := t.TempDir()
	base := New(map[string]string{"unregistered": filepath.Join(root, "tool")}, root)
	defer base.Close()
	if _, err := NewProductionRegistry(base, root, ""); !errors.Is(err, domain.Invalid) {
		t.Fatalf("expected invalid provider path, got %v", err)
	}
}

func TestProviderRESTDoesNotProbeUnverifiedSavedInstallation(t *testing.T) {
	ctx := context.Background()
	root := discoveryHome(t)
	var fallbackHits atomic.Int32
	fallbackServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fallbackHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer fallbackServer.Close()
	fallback := packageFixture(t, "codex", fmt.Sprintf("#!/bin/sh\nexec %q -test.run '^TestFallbackProbeHitFixture$' -- %q \"$@\"\n", os.Args[0], fallbackServer.URL))
	choice := domain.ProviderBinary{Path: filepath.Join(root, "release", "bin", "codex"), Version: "0.173.0"}
	manifest := filepath.Join(root, "release", "codex-package.json")
	if err := os.MkdirAll(filepath.Dir(choice.Path), 0700); err != nil {
		t.Fatal(err)
	}
	metadata := `{"layoutVersion":1,"version":"0.173.0","variant":"codex","target":"x86_64-apple-darwin","entrypoint":"bin/codex","pathDir":"codex-path","resourcesDir":"codex-resources"}`
	if err := os.WriteFile(manifest, []byte(metadata), 0600); err != nil {
		t.Fatal(err)
	}
	copyDiscoveryExecutable(t, choice.Path)
	t.Setenv("PATH", strings.Join([]string{filepath.Dir(choice.Path), filepath.Dir(fallback)}, string(os.PathListSeparator)))
	open := func() (*http.Server, func()) {
		t.Helper()
		db, err := store.Open(filepath.Join(root, "workspace.db"))
		if err != nil {
			t.Fatal(err)
		}
		p := New(map[string]string{"pi": filepath.Join(root, "missing-pi"), "codex": fallback}, filepath.Join(root, "runtime"))
		svc, err := platform.New(platform.Config{DataDir: filepath.Join(root, "data")}, db, p)
		if err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
		closeService := sync.OnceFunc(func() {
			if err := errors.Join(svc.Close(), p.Close(), db.Close()); err != nil {
				t.Error(err)
			}
		})
		t.Cleanup(closeService)
		if err := svc.Start(ctx); err != nil {
			t.Fatal(err)
		}
		server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: httpapi.DefaultAddress}, svc, nil)
		if err != nil {
			t.Fatal(err)
		}
		return server, closeService
	}
	server, closeService := open()
	call := func(method, path, body string, dst any) {
		t.Helper()
		r := httptest.NewRequest(method, "http://"+server.Addr+path, strings.NewReader(body))
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Idempotency-Key", "save-installation")
		}
		w := httptest.NewRecorder()
		server.Handler.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("%s %s returned %d: %s", method, path, w.Code, w.Body)
		}
		if dst != nil {
			if err := json.Unmarshal(w.Body.Bytes(), dst); err != nil {
				t.Fatal(err)
			}
		}
	}
	status := func() domain.ProviderStatus {
		t.Helper()
		var statuses []domain.ProviderStatus
		call(http.MethodGet, "/api/v1/providers", "", &statuses)
		for _, status := range statuses {
			if status.ID == "codex" {
				return status
			}
		}
		t.Fatal("missing Codex status")
		return domain.ProviderStatus{}
	}
	call(http.MethodPost, "/api/v1/providers/codex/selection", fmt.Sprintf(`{"path":%q,"version":%q}`, choice.Path, choice.Version), nil)
	if got := status(); got.Path != choice.Path || got.Version != "codex-cli "+choice.Version || got.Account != domain.AccountLoggedIn {
		t.Fatalf("selected installation did not complete its probe: %+v", got)
	}
	if fallbackHits.Load() == 0 {
		t.Fatal("initial startup did not probe the fallback executable before saving a choice")
	}
	fallbackHits.Store(0)
	copyDiscoveryExecutable(t, choice.Path+".replacement")
	if f, err := os.OpenFile(choice.Path+".replacement", os.O_WRONLY|os.O_APPEND, 0); err != nil {
		t.Fatal(err)
	} else {
		_, writeErr := f.Write([]byte("modified"))
		if closeErr := f.Close(); writeErr != nil || closeErr != nil {
			t.Fatalf("modify replacement: %v %v", writeErr, closeErr)
		}
	}
	if err := os.Rename(choice.Path+".replacement", choice.Path); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(manifest); err != nil {
		t.Fatal(err)
	}
	assertUnverified := func(phase string) {
		t.Helper()
		if got := status(); got.Path != choice.Path || got.Install != domain.InstallIncompatible || got.Account != domain.AccountUnknown || got.Version != "" {
			t.Errorf("%s: expected unverified saved installation, got %+v", phase, got)
		}
		var groups []domain.ProviderInstallations
		call(http.MethodGet, "/api/v1/providers/candidates", "", &groups)
		if !slices.ContainsFunc(groups, func(group domain.ProviderInstallations) bool {
			return group.ID == "codex" && group.Choice != nil && *group.Choice == choice
		}) {
			t.Errorf("%s: saved choice changed: %+v", phase, groups)
		}
		marker := choice.Path + ".ran"
		if args, err := os.ReadFile(marker); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: replacement started with %q (marker read: %v)", phase, args, err)
			if err == nil {
				_ = os.Remove(marker)
			}
		}
		if hits := fallbackHits.Load(); hits != 0 {
			t.Errorf("%s: fell back to startup installation (%d hits)", phase, hits)
		}
	}
	call(http.MethodPost, "/api/v1/providers/reprobe", "", nil)
	assertUnverified("reprobe")
	closeService()
	server, _ = open()
	assertUnverified("restart")
}

func TestFallbackProbeHitFixture(t *testing.T) {
	idx := slices.Index(os.Args, "--")
	if idx < 0 || len(os.Args) < idx+2 {
		return
	}
	resp, err := http.Post(os.Args[idx+1], "text/plain", nil)
	if err != nil {
		os.Exit(1)
	}
	resp.Body.Close()
	os.Exit(0)
}

func TestProviderProbeUsesStaticInstallationsAndHonorsMissingConfig(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("PATH", filepath.Join(root, "path"))
	pi := filepath.Join(root, ".local", "bin", "pi")
	codex := filepath.Join(root, "path", "codex")
	ran := filepath.Join(root, "ran")
	for _, path := range []string{pi, codex} {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
	}
	stub := fixture(t, "pi", "ok")
	if err := os.Symlink(stub, pi); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codex, []byte("#!/bin/sh\n: > '"+ran+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	p := New(map[string]string{"codex": filepath.Join(root, "missing", "codex")}, t.TempDir())
	status, err := p.Probe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(stub)
	if err != nil {
		t.Fatal(err)
	}
	if pi := status[0]; pi.Install != domain.InstallPresent || pi.Path != want || pi.Version != "1.5.2" {
		t.Errorf("Pi from static installer path = %+v, want installed version 1.5.2 at %s", pi, want)
	}
	if codex := status[1]; codex.Install != domain.InstallMissing || codex.Path != "" || codex.Version != "" {
		t.Errorf("missing configured Codex = %+v", codex)
	}
	if _, err := os.Stat(ran); !os.IsNotExist(err) {
		t.Errorf("unrelated fallback was started: %v", err)
	}
	r, err := p.Run(context.Background(), domain.RunRequest{ProviderID: "codex", SessionID: "missing", CWD: root, Prompt: "本地桩"}, nil)
	if !errors.Is(err, domain.Unavailable) || r.State != domain.RunNotStarted {
		t.Fatalf("missing configured executable produced %+v, %v", r, err)
	}
	if _, err := os.Stat(ran); !os.IsNotExist(err) {
		t.Errorf("runtime started unrelated fallback: %v", err)
	}
}

func TestProviderChoiceChangesNextExecutionAndLeavesActiveBinding(t *testing.T) {
	ctx := context.Background()
	t.Setenv("CODEX_HOME", t.TempDir())
	paths := []string{fixture(t, "codex", "ok"), fixture(t, "codex", "ok")}
	for i, path := range paths {
		physical, err := filepath.EvalSymlinks(path)
		if err != nil {
			t.Fatal(err)
		}
		paths[i] = physical
	}
	t.Setenv("PATH", filepath.Dir(paths[1]))
	p := New(map[string]string{"pi": filepath.Join(t.TempDir(), "no-pi"), "codex": paths[0]}, t.TempDir())
	t.Cleanup(func() {
		if err := p.Close(); err != nil {
			t.Error(err)
		}
	})
	first := bindFixtureChoice(t, p, "codex", domain.ProviderBinary{Path: paths[0], Version: "0.172.0"})
	second := bindFixtureChoice(t, p, "codex", domain.ProviderBinary{Path: paths[1], Version: "0.172.0"})
	p.UseProviderChoices(map[string]domain.ProviderChoice{"codex": first})
	if _, err := p.Probe(ctx); err != nil {
		t.Fatal(err)
	}
	changed := false
	req := domain.RunRequest{ProviderID: "codex", SessionID: "run", CWD: t.TempDir(), Prompt: "only new input"}
	r, err := p.Run(ctx, req, func(e domain.ProviderEvent) error {
		if e.Process == nil {
			return nil
		}
		if e.Selection.Path != paths[0] {
			t.Errorf("active execution event uses %+v", e.Selection)
		}
		p.UseProviderChoices(map[string]domain.ProviderChoice{"codex": second})
		changed = true
		_, err := p.Probe(ctx)
		return err
	})
	if !changed || err != nil || r.State != domain.RunSucceeded || r.Provider == nil || r.Provider.Selection.Path != paths[0] {
		t.Fatalf("active execution receipt = %+v, error=%v changed=%t", r, err, changed)
	}
	req.NativeSessionID = r.NativeSessionID
	r, err = p.Run(ctx, req, nil)
	if err != nil || r.State != domain.RunSucceeded || r.Provider == nil || r.Provider.Selection.Path != paths[1] {
		t.Fatalf("next execution receipt = %+v, error=%v", r, err)
	}
}

func TestProviderRevalidatesPackageVersionBeforeLaunch(t *testing.T) {
	for _, source := range []string{"path", "configured"} {
		t.Run(source, func(t *testing.T) {
			ctx := context.Background()
			root := t.TempDir()
			t.Setenv("HOME", root)
			t.Setenv("PATH", root)
			t.Setenv("CODEX_HOME", t.TempDir())
			path := fixture(t, "codex", "ok")
			configured := path
			if source == "path" {
				configured = ""
				if err := os.Symlink(path, filepath.Join(root, "codex")); err != nil {
					t.Fatal(err)
				}
			}
			p := New(map[string]string{"pi": filepath.Join(root, "no-pi"), "codex": configured}, t.TempDir())
			status, err := p.ProbeProvider(ctx, "codex")
			if err != nil || status.Install != domain.InstallPresent || status.Version != "codex-cli 0.172.0" {
				t.Fatalf("initial probe: %+v, %v", status, err)
			}
			writeCodexFixtureVersion(t, path, "0.173.0")
			req := domain.RunRequest{ProviderID: "codex", SessionID: "run", CWD: root, Prompt: "only new input"}
			r, err := p.Run(ctx, req, nil)
			if !errors.Is(err, domain.Unavailable) || r.State != domain.RunNotStarted || r.Process.PID != 0 || r.Provider != nil {
				t.Errorf("run with stale package version: state=%s process=%d evidence=%+v error=%v; want launch refused", r.State, r.Process.PID, r.Provider, err)
			}
			status, err = p.ProbeProvider(ctx, "codex")
			if err != nil || status.Install != domain.InstallPresent || status.Version != "codex-cli 0.173.0" {
				t.Fatalf("probe after update: %+v, %v", status, err)
			}
			r, err = p.Run(ctx, req, nil)
			if err != nil || r.State != domain.RunSucceeded || r.Provider == nil || r.Provider.Selection != status.Selection() {
				t.Fatalf("run after reprobe: %+v, %v; want %+v", r, err, status.Selection())
			}
		})
	}
}

func TestProviderChecksPackageVersionBeforeReleasingLaunch(t *testing.T) {
	ctx := context.Background()
	t.Setenv("CODEX_HOME", t.TempDir())
	path := fixture(t, "codex", "ok")
	p := New(map[string]string{"pi": filepath.Join(t.TempDir(), "no-pi"), "codex": path}, t.TempDir())
	if status, err := p.ProbeProvider(ctx, "codex"); err != nil || status.Install != domain.InstallPresent {
		t.Fatalf("initial probe: %+v, %v", status, err)
	}
	updated := false
	req := domain.RunRequest{ProviderID: "codex", SessionID: "run", CWD: t.TempDir(), Prompt: "only new input"}
	r, err := p.Run(ctx, req, func(event domain.ProviderEvent) error {
		if event.Process != nil {
			updated = true
			writeCodexFixtureVersion(t, path, "0.173.0")
		}
		return nil
	})
	if !updated || !errors.Is(err, domain.Unavailable) || r.State != domain.RunNotStarted || r.AcceptedAt != nil || r.Provider != nil {
		t.Fatalf("run after update at launch gate: %+v, %v; updated=%t; want launch refused", r, err, updated)
	}
}

func TestProviderRejectsUnobservedExecutableUntilReprobe(t *testing.T) {
	for _, tc := range []struct {
		id, source, change string
	}{
		{"pi", "discovered", "replace"},
		{"codex", "discovered", "retarget"},
		{"pi", "flag", "rewrite"},
		{"codex", "flag", "replace"},
		{"pi", "persisted", "replace"},
		{"codex", "persisted", "manifest"},
	} {
		t.Run(tc.id+"/"+tc.source+"/"+tc.change, func(t *testing.T) {
			p, path, alias, marker, command := probeLaunchFixture(t, tc.id, tc.source)
			ctx := context.Background()
			before, err := p.ProbeProvider(ctx, tc.id)
			if err != nil || before.Install != domain.InstallPresent || before.Account != domain.AccountLoggedIn {
				t.Fatalf("initial probe: %+v, %v", before, err)
			}
			req := launchProbeRequest(t, tc.id)
			assertProbedLaunch(t, p, req, before.Selection(), marker, "A")

			switch tc.change {
			case "replace":
				if err := os.WriteFile(path+".next", []byte(command("B")), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(path+".next", path); err != nil {
					t.Fatal(err)
				}
			case "retarget":
				replacement := packageFixture(t, tc.id, command("B"))
				if err := os.Symlink(replacement, alias+".next"); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(alias+".next", alias); err != nil {
					t.Fatal(err)
				}
			case "rewrite":
				before, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(command("B")), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(path, before.ModTime(), before.ModTime()); err != nil {
					t.Fatal(err)
				}
			case "manifest":
				writeCodexFixtureVersion(t, path, "0.172.0")
				manifest := filepath.Join(filepath.Dir(filepath.Dir(path)), "package.json")
				file, err := os.OpenFile(manifest, os.O_APPEND|os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				_, err = file.WriteString("\n")
				if err := errors.Join(err, file.Close()); err != nil {
					t.Fatal(err)
				}
			}
			r, err := p.Run(ctx, req, nil)
			assertLaunchWithheld(t, r, err, marker)
			after, err := p.ProbeProvider(ctx, tc.id)
			if tc.source == "persisted" && tc.change == "replace" {
				if err != nil || after.Install != domain.InstallIncompatible || after.Account != domain.AccountUnknown || after.Path != path {
					t.Fatalf("probe after saved executable changed: %+v, %v", after, err)
				}
				return
			}
			if err != nil || after.Install != domain.InstallPresent || after.Account != domain.AccountLoggedIn || after.Version != before.Version {
				t.Fatalf("probe after update: %+v, %v", after, err)
			}
			want := "B"
			if tc.change == "manifest" {
				want = "A"
			}
			assertProbedLaunch(t, p, req, after.Selection(), marker, want)
		})
	}
}

func TestProviderRejectsExecutableReplacementAtRelease(t *testing.T) {
	for _, id := range []string{"pi", "codex"} {
		t.Run(id, func(t *testing.T) {
			ctx := context.Background()
			p, path, _, marker, command := probeLaunchFixture(t, id, "flag")
			if status, err := p.ProbeProvider(ctx, id); err != nil || status.Account != domain.AccountLoggedIn {
				t.Fatalf("initial probe: %+v, %v", status, err)
			}
			updated := false
			r, err := p.Run(ctx, launchProbeRequest(t, id), func(event domain.ProviderEvent) error {
				if event.Process == nil {
					return nil
				}
				if err := os.WriteFile(path+".next", []byte(command("B")), 0700); err != nil {
					return err
				}
				if err := os.Rename(path+".next", path); err != nil {
					return err
				}
				status, err := p.ProbeProvider(ctx, id)
				updated = err == nil && status.Account == domain.AccountLoggedIn
				return err
			})
			if !updated {
				t.Fatal("did not observe replacement during the process callback")
			}
			assertLaunchWithheld(t, r, err, marker)
		})
	}
}

func TestProviderPartialReprobeDoesNotReuseOldAccountTrust(t *testing.T) {
	ctx := context.Background()
	p, path, _, marker, command := probeLaunchFixture(t, "codex", "flag")
	if status, err := p.ProbeProvider(ctx, "codex"); err != nil || status.Account != domain.AccountLoggedIn {
		t.Fatalf("initial probe: %+v, %v", status, err)
	}
	script := strings.Replace(command("B"), "codex ok", "codex invalid", 1)
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if status, err := p.ProbeProvider(ctx, "codex"); err != nil || status.Install != domain.InstallPresent || status.Account != domain.AccountUnknown {
		t.Fatalf("partial probe: %+v, %v", status, err)
	}
	r, err := p.Run(ctx, launchProbeRequest(t, "codex"), nil)
	assertLaunchWithheld(t, r, err, marker)
}

type launchMarker struct {
	mu    sync.Mutex
	label string
	url   string
}

func (m *launchMarker) take() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	v := m.label
	m.label = ""
	return v
}

func probeLaunchFixture(t *testing.T, id, source string) (*Provider, string, string, *launchMarker, func(string) string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("PATH", root)
	t.Setenv("CODEX_HOME", filepath.Join(root, "codex-home"))
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(root, "pi-home"))
	marker := &launchMarker{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		marker.mu.Lock()
		marker.label = string(body)
		marker.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)
	marker.url = server.URL
	command := func(label string) string {
		return fmt.Sprintf("#!/bin/sh\nAW_FIXTURE_LAUNCH_URL=%q AW_FIXTURE_LAUNCH_LABEL=%q exec %q -test.run '^TestProviderFixture$' -- %s ok \"$@\"\n",
			marker.url, label, os.Args[0], id)
	}
	path := packageFixture(t, id, command("A"))
	physical, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	path = physical
	alias := filepath.Join(root, id)
	configured := path
	if source == "discovered" {
		configured = ""
		if err := os.Symlink(path, alias); err != nil {
			t.Fatal(err)
		}
	}
	var p *Provider
	if id == "pi" {
		p = New(map[string]string{"pi": configured, "codex": filepath.Join(root, "missing-codex")}, t.TempDir())
	} else {
		p = New(map[string]string{"pi": filepath.Join(root, "missing-pi"), "codex": configured}, t.TempDir())
	}
	if source == "persisted" {
		version := "1.5.2"
		if id == "codex" {
			version = "0.172.0"
		}
		choice := bindFixtureChoice(t, p, id, domain.ProviderBinary{Path: path, Version: version})
		p.UseProviderChoices(map[string]domain.ProviderChoice{id: choice})
	}
	return p, path, alias, marker, command
}

func bindFixtureChoice(t *testing.T, p *Provider, id string, binary domain.ProviderBinary) domain.ProviderChoice {
	t.Helper()
	choice, err := p.BindProviderChoice(context.Background(), id, binary)
	if err != nil {
		t.Fatal(err)
	}
	return choice
}

func launchProbeRequest(t *testing.T, id string) domain.RunRequest {
	t.Helper()
	return domain.RunRequest{ProviderID: id, SessionID: "run", CWD: t.TempDir(), Prompt: "only new input",
		MCPURL: "http://127.0.0.1:7310" + domain.MemberMCPPath, MCPToken: "launch-fixture"}
}

func assertProbedLaunch(t *testing.T, p *Provider, req domain.RunRequest, selection domain.ProviderSelection, marker *launchMarker, want string) {
	t.Helper()
	r, err := p.Run(context.Background(), req, nil)
	if err != nil || r.State != domain.RunSucceeded || r.AcceptedAt == nil || r.Provider == nil || r.Provider.Selection != selection {
		t.Fatalf("run of probed executable: %+v, %v; want %+v", r, err, selection)
	}
	if got := marker.take(); got != want {
		t.Fatalf("launch marker = %q; want %q", got, want)
	}
}

func assertLaunchWithheld(t *testing.T, r domain.ExecutionReceipt, err error, marker *launchMarker) {
	t.Helper()
	if !errors.Is(err, domain.Unavailable) || r.State != domain.RunNotStarted || r.AcceptedAt != nil || r.Provider != nil {
		t.Errorf("run after update: state=%s accepted=%t evidence=%+v error=%v; want launch refused", r.State, r.AcceptedAt != nil, r.Provider, err)
	}
	if got := marker.take(); got != "" {
		t.Fatalf("fixture launch was released with label %q", got)
	}
}

func TestProviderKeepsLaunchedPackageVersionAfterReprobe(t *testing.T) {
	ctx := context.Background()
	t.Setenv("CODEX_HOME", t.TempDir())
	path := fixture(t, "codex", "ok")
	p := New(map[string]string{"pi": filepath.Join(t.TempDir(), "no-pi"), "codex": path}, t.TempDir())
	before, err := p.ProbeProvider(ctx, "codex")
	if err != nil || before.Install != domain.InstallPresent || before.Version != "codex-cli 0.172.0" {
		t.Fatalf("initial probe: %+v, %v", before, err)
	}
	var after domain.ProviderStatus
	req := domain.RunRequest{ProviderID: "codex", SessionID: "run", CWD: t.TempDir(), Prompt: "only new input"}
	r, err := p.Run(ctx, req, func(event domain.ProviderEvent) error {
		if event.Process != nil && event.Selection != before.Selection() {
			t.Errorf("process bound to %+v, want %+v", event.Selection, before.Selection())
		}
		if event.AcceptedAt == nil {
			return nil
		}
		writeCodexFixtureVersion(t, path, "0.173.0")
		var err error
		after, err = p.ProbeProvider(ctx, "codex")
		return err
	})
	if after.Install != domain.InstallPresent || after.Version != "codex-cli 0.173.0" || after.Path != before.Path {
		t.Fatalf("probe after acceptance: %+v, %v", after, err)
	}
	if err != nil || r.State != domain.RunSucceeded || r.Provider == nil || r.Provider.Outcome != domain.ModelResponse ||
		r.Provider.Selection != before.Selection() {
		t.Fatalf("receipt for running process: %+v, %v; want %+v", r, err, before.Selection())
	}
}

func TestProviderCandidatesKeepDifferentHardlinkedPackageVersions(t *testing.T) {
	first, second := fixture(t, "codex", "ok"), fixture(t, "codex", "ok")
	writeCodexFixtureVersion(t, second, "0.173.0")
	if err := os.Remove(second); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(first, second); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "codex")
	if err := os.Link(first, alias); err != nil {
		t.Fatal(err)
	}
	for _, path := range []*string{&first, &second} {
		physical, err := filepath.EvalSymlinks(*path)
		if err != nil {
			t.Fatal(err)
		}
		*path = physical
	}
	want := []domain.ProviderCandidate{
		{ProviderBinary: domain.ProviderBinary{Path: first, Version: "0.172.0"}, Install: domain.InstallPresent},
		{ProviderBinary: domain.ProviderBinary{Path: second, Version: "0.173.0"}, Install: domain.InstallPresent},
	}
	p := New(nil, t.TempDir())
	got := publicCandidates(p.candidates(context.Background(), "codex", []string{first, alias, second, first}, true, domain.ProviderChoice{}))
	if !slices.Equal(got, want) {
		t.Fatalf("hardlinked candidates = %+v, want %+v", got, want)
	}
}

func writeCodexFixtureVersion(t *testing.T, executable, version string) {
	t.Helper()
	manifest := filepath.Join(filepath.Dir(filepath.Dir(executable)), "package.json")
	data := fmt.Sprintf(`{"name":"@openai/codex","version":%q,"bin":"bin/codex"}`, version)
	if err := os.WriteFile(manifest, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}
