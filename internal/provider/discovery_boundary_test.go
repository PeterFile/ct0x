package provider

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestProviderDiscoverySkipsUnownedNativeExecutables(t *testing.T) {
	for _, id := range []string{"pi", "codex"} {
		t.Run(id, func(t *testing.T) {
			root := discoveryHome(t)
			unowned := filepath.Join(root, ".local", "bin", id)
			copyDiscoveryExecutable(t, unowned)
			installed, err := filepath.EvalSymlinks(fixture(t, id, "ok"))
			if err != nil {
				t.Fatal(err)
			}
			alias := filepath.Join(root, ".npm-global", "bin", id)
			if err := os.MkdirAll(filepath.Dir(alias), 0700); err != nil {
				t.Fatal(err)
			}
			if id == "codex" {
				module := filepath.Join(filepath.Dir(alias), "node_modules", "@openai", "codex")
				if err := os.MkdirAll(filepath.Dir(module), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Dir(filepath.Dir(installed)), module); err != nil {
					t.Fatal(err)
				}
				shim := fmt.Sprintf("#!/bin/sh\n(: > %q) 2>/dev/null || true\nbasedir=%q\nexec /bin/sh \"$basedir/node_modules/@openai/codex/bin/codex\" \"$@\"\n", alias+".ran", filepath.Dir(alias))
				if err := os.WriteFile(alias, []byte(shim), 0700); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Symlink(installed, alias); err != nil {
				t.Fatal(err)
			}
			p := testRegistry(t, map[string]string{"codex": filepath.Join(root, "missing-codex")}, t.TempDir())
			if id == "codex" {
				p = testRegistry(t, map[string]string{"pi": filepath.Join(root, "missing-pi")}, t.TempDir())
			}
			ctx := context.Background()
			groups, err := p.ProviderInstallations(ctx)
			if err != nil {
				t.Fatal(err)
			}
			index := slices.IndexFunc(groups, func(g domain.ProviderInstallations) bool { return g.ID == id })
			if index == -1 {
				t.Fatalf("missing installation group %s", id)
			}
			candidates := groups[index].Candidates
			if len(candidates) == 0 || (candidates[0].Path != installed && candidates[0].Path != unowned && candidates[0].Path != alias) {
				t.Fatalf("no temporary installation first in discovery: %+v", candidates)
			}
			if candidates[0].Path != installed || candidates[0].Install != domain.InstallPresent ||
				slices.ContainsFunc(candidates, func(c domain.ProviderCandidate) bool { return c.Path == unowned }) {
				t.Errorf("installation candidates = %+v; want packaged installation first and unsigned executable excluded", candidates)
			}
			status, err := p.ProbeProvider(ctx, id)
			if err != nil || status.Path != installed || status.Install != domain.InstallPresent || !status.ObservedCapabilities.Resume {
				t.Errorf("automatic probe = %+v, %v; want handshake with packaged installation %s", status, err, installed)
			}
			if ran, err := os.ReadFile(unowned + ".ran"); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("unowned native executable must not start, marker = %q, error = %v", ran, err)
			}
			if _, err := os.Stat(alias + ".ran"); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("automatic discovery must reach the declared entrypoint without running the npm shim: %v", err)
			}
			if t.Failed() {
				return
			}
			t.Logf("probe handshook with %s, and both execution sentinels are absent", installed)
			if id == "codex" {
				if err := os.Chmod(installed, 0600); err != nil {
					t.Fatal(err)
				}
				configured := testRegistry(t, map[string]string{"pi": filepath.Join(root, "missing-pi"), "codex": alias}, t.TempDir())
				choice := bindFixtureChoice(t, configured, id, domain.ProviderBinary{Path: alias, Version: "0.172.0"})
				p.UseProviderChoices(map[string]domain.ProviderChoice{id: choice})
				status, err := p.ProbeProvider(ctx, id)
				if err != nil || status.Path != alias || status.Install != domain.InstallPresent || !status.ObservedCapabilities.Resume {
					t.Fatalf("saved shim with a readable script target: %+v, %v", status, err)
				}
			}
		})
	}
}

func TestProviderSelectsPiStandaloneAlternative(t *testing.T) {
	root := discoveryHome(t)
	install := func(version string) domain.ProviderBinary {
		dir := filepath.Join(root, ".local", "share", "pi", version)
		path := filepath.Join(dir, "pi")
		copyDiscoveryExecutable(t, path)
		manifest := fmt.Sprintf(`{"name":"@earendil-works/pi-coding-agent","version":%q,"bin":{"pi":"dist/bundle/cli.js"}}`, version)
		if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(manifest), 0600); err != nil {
			t.Fatal(err)
		}
		return domain.ProviderBinary{Path: path, Version: version}
	}
	old, active, alternate := install("1.5.1"), install("1.5.2"), install("1.5.3")
	bin := filepath.Join(root, ".local", "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(active.Path, filepath.Join(bin, "pi")); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	p := testRegistry(t, map[string]string{"codex": filepath.Join(root, "missing-codex")}, t.TempDir())
	groups, err := p.ProviderInstallations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(groups, func(group domain.ProviderInstallations) bool { return group.ID == "pi" })
	if i < 0 {
		t.Fatal("missing Pi installation group")
	}
	candidates := groups[i].Candidates
	if len(candidates) == 0 || candidates[0].ProviderBinary != active || candidates[0].Install != domain.InstallPresent ||
		!slices.ContainsFunc(candidates, func(candidate domain.ProviderCandidate) bool {
			return candidate.ProviderBinary == alternate && candidate.Install == domain.InstallPresent
		}) {
		t.Errorf("Pi candidates = %+v, want launcher target first and the other release selectable", candidates)
	}
	if !slices.ContainsFunc(candidates, func(candidate domain.ProviderCandidate) bool {
		return candidate.ProviderBinary == old && candidate.Install == domain.InstallIncompatible
	}) {
		t.Errorf("unsupported standalone Pi release was not marked incompatible: %+v", candidates)
	}
	if _, err := p.BindProviderChoice(ctx, "pi", old); !errors.Is(err, domain.Conflict) {
		t.Errorf("binding unsupported Pi release: %v", err)
	}
	choice, err := p.BindProviderChoice(ctx, "pi", alternate)
	if err != nil || choice.ProviderBinary != alternate || choice.ContentSHA256 == "" {
		t.Fatalf("binding alternate Pi release = %+v, %v", choice, err)
	}
	p.UseProviderChoices(map[string]domain.ProviderChoice{"pi": choice})
	entry, _ := p.lookup("pi")
	driver := entry.driver.(*piDriver)
	if path, allowProbe, err := driver.installation(driver.choice()); err != nil || path != alternate.Path || allowProbe {
		t.Fatalf("pinned Pi installation = %q, %v, %v", path, allowProbe, err)
	}
	for _, binary := range []domain.ProviderBinary{old, active, alternate} {
		if _, err := os.Stat(binary.Path + ".ran"); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("listing or selecting a Pi release invoked %s: %v", binary.Path, err)
		}
	}
}

func TestProviderExplicitRenamedCodexBindsCompatibleExecutable(t *testing.T) {
	root := discoveryHome(t)
	path := filepath.Join(root, "bin", "codex-0.173.0")
	copyDiscoveryExecutable(t, path)
	p := testRegistry(t, map[string]string{"pi": filepath.Join(root, "missing-pi"), "codex": path}, t.TempDir())
	ctx := context.Background()
	req := domain.RunRequest{ProviderID: "codex", SessionID: "renamed", CWD: root, Prompt: "only new input"}
	if receipt, err := p.Run(ctx, req, nil); !errors.Is(err, domain.Unavailable) || receipt.State != domain.RunNotStarted || receipt.Process.PID != 0 {
		t.Errorf("unprobed renamed executable: %+v, %v", receipt, err)
	}
	status, err := p.ProbeProvider(ctx, "codex")
	if err != nil || status.Install != domain.InstallPresent || status.Path != path || status.Version != "codex-cli 0.173.0" || !status.ObservedCapabilities.Resume {
		t.Fatalf("explicit probe: %+v, %v; want version and App Server handshake at %s", status, err, path)
	}
	chosen := domain.ProviderBinary{Path: path, Version: "0.173.0"}
	bound, err := p.BindProviderChoice(ctx, "codex", chosen)
	if err != nil {
		t.Fatalf("validate compatible explicit installation: %v", err)
	}
	p.UseProviderChoices(map[string]domain.ProviderChoice{"codex": bound})
	if got, err := p.ProbeProvider(ctx, "codex"); err != nil || got.Install != domain.InstallPresent || got.Selection() != status.Selection() {
		t.Fatalf("reprobe of verified saved installation: %+v, %v; want %+v", got, err, status.Selection())
	}
	if receipt, err := p.Run(ctx, req, nil); err != nil || receipt.State != domain.RunSucceeded ||
		receipt.Provider == nil || receipt.Provider.Selection != status.Selection() {
		t.Fatalf("bound execution: %+v, %v; want %+v", receipt, err, status.Selection())
	}
	copyDiscoveryExecutable(t, path+".new")
	if err := os.Rename(path+".new", path); err != nil {
		t.Fatal(err)
	}
	if receipt, err := p.Run(ctx, req, nil); !errors.Is(err, domain.Unavailable) || receipt.State != domain.RunNotStarted || receipt.Process.PID != 0 {
		t.Fatalf("replaced explicit executable: %+v, %v", receipt, err)
	}
	if got, err := p.ProbeProvider(ctx, "codex"); err != nil || got.Install != domain.InstallPresent || got.Selection() != status.Selection() {
		t.Fatalf("fresh probe did not verify identical file contents: %+v, %v", got, err)
	}
	t.Logf("bound %s to %s, replacement required a fresh probe even with identical bytes", status.Version, status.Path)
}

func TestProviderStartupPathCanProbeNativeVersion(t *testing.T) {
	for _, id := range []string{"pi", "codex"} {
		t.Run(id, func(t *testing.T) {
			root := discoveryHome(t)
			path := filepath.Join(root, id)
			copyDiscoveryExecutable(t, path)
			p := testRegistry(t, map[string]string{id: path}, t.TempDir())
			status, err := p.ProbeProvider(context.Background(), id)
			if err != nil || status.Install != domain.InstallIncompatible || status.Path != path {
				t.Fatalf("startup path probe = %+v, %v", status, err)
			}
			if args, err := os.ReadFile(path + ".ran"); err != nil || string(args) != "--version" {
				t.Fatalf("startup path probe invoked %q, %v; want --version only", args, err)
			}
		})
	}
}

func TestProviderExplicitVersionWithoutHandshakeDoesNotBind(t *testing.T) {
	root := discoveryHome(t)
	path := filepath.Join(root, "bin", "codex-invalid-handshake")
	copyDiscoveryExecutable(t, path)
	p := testRegistry(t, map[string]string{"pi": filepath.Join(root, "missing-pi"), "codex": path}, t.TempDir())
	ctx := context.Background()
	status, err := p.ProbeProvider(ctx, "codex")
	if err != nil || status.Install != domain.InstallIncompatible || status.Version != "codex-cli 0.173.0" || status.ObservedCapabilities.Resume || status.Account != domain.AccountUnknown {
		t.Fatalf("failed handshake status: %+v, %v", status, err)
	}
	req := domain.RunRequest{ProviderID: "codex", SessionID: "invalid", CWD: root, Prompt: "only new input"}
	if receipt, err := p.Run(ctx, req, nil); !errors.Is(err, domain.Unavailable) || receipt.State != domain.RunNotStarted || receipt.Process.PID != 0 {
		t.Fatalf("executable with failed handshake reached launch: %+v, %v", receipt, err)
	}
}

func discoveryHome(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", root)
	t.Setenv("PATH", filepath.Join(root, "path"))
	t.Setenv("BUN_INSTALL", filepath.Join(root, ".bun"))
	t.Setenv("NVM_DIR", filepath.Join(root, ".nvm"))
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(root, "pi"))
	t.Setenv("CODEX_HOME", filepath.Join(root, "codex"))
	return root
}

func copyDiscoveryExecutable(t *testing.T, path string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bin, 0700); err != nil {
		t.Fatal(err)
	}
}

func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch filepath.Base(os.Args[0]) {
		case "pi", "codex":
			if filepath.Base(os.Args[0]) == "codex" && slices.Contains(os.Args[1:], "app-server") {
				if _, err := os.Stat(filepath.Join(filepath.Dir(filepath.Dir(os.Args[0])), "codex-package.json")); err == nil {
					os.Args = append([]string{os.Args[0], "--", "codex", "ok"}, os.Args[1:]...)
					TestProviderFixture(nil)
					os.Exit(2)
				}
			}
			if err := os.WriteFile(os.Args[0]+".ran", []byte(strings.Join(os.Args[1:], " ")), 0600); err != nil {
				os.Exit(2)
			}
			fmt.Println("unrelated program")
			os.Exit(0)
		case "codex-0.173.0", "codex-invalid-handshake":
			if len(os.Args) == 2 && os.Args[1] == "--version" {
				fmt.Println("codex-cli 0.173.0")
				os.Exit(0)
			}
			if filepath.Base(os.Args[0]) == "codex-0.173.0" && slices.Contains(os.Args[1:], "app-server") {
				os.Args = append([]string{os.Args[0], "--", "codex", "ok"}, os.Args[1:]...)
				TestProviderFixture(nil)
			}
			os.Exit(2)
		}
	}
	os.Exit(m.Run())
}
