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
	p := New("", filepath.Join(root, "missing", "codex"), t.TempDir())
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
	p := New(filepath.Join(t.TempDir(), "no-pi"), paths[0], t.TempDir())
	t.Cleanup(func() {
		if err := p.Close(); err != nil {
			t.Error(err)
		}
	})
	p.UseProviderChoices(map[string]domain.ProviderBinary{"codex": {Path: paths[0], Version: "0.172.0"}})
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
		p.UseProviderChoices(map[string]domain.ProviderBinary{"codex": {Path: paths[1], Version: "0.172.0"}})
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
			p := New(filepath.Join(root, "no-pi"), configured, t.TempDir())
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
	p := New(filepath.Join(t.TempDir(), "no-pi"), path, t.TempDir())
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

func probeLaunchFixture(t *testing.T, id, source string) (*Provider, string, string, string, func(string) string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("PATH", root)
	t.Setenv("CODEX_HOME", filepath.Join(root, "codex-home"))
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(root, "pi-home"))
	marker := filepath.Join(root, "released")
	command := func(label string) string {
		return fmt.Sprintf(`#!/bin/sh
if [ "$AW_MEMBER_MCP_TOKEN" = "launch-fixture" ] || /usr/bin/grep -q 'Bearer launch-fixture' "$CODEX_HOME/config.toml" 2>/dev/null; then
  printf '%%s' %q > %q || exit 11
fi
exec %q -test.run '^TestProviderFixture$' -- %s ok "$@"
`, label, marker, os.Args[0], id)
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
		p = New(configured, filepath.Join(root, "missing-codex"), t.TempDir())
	} else {
		p = New(filepath.Join(root, "missing-pi"), configured, t.TempDir())
	}
	if source == "persisted" {
		version := "1.5.2"
		if id == "codex" {
			version = "0.172.0"
		}
		p.UseProviderChoices(map[string]domain.ProviderBinary{id: {Path: path, Version: version}})
	}
	return p, path, alias, marker, command
}

func launchProbeRequest(t *testing.T, id string) domain.RunRequest {
	t.Helper()
	return domain.RunRequest{ProviderID: id, SessionID: "run", CWD: t.TempDir(), Prompt: "only new input",
		MCPURL: "http://127.0.0.1:7310" + domain.MemberMCPPath, MCPToken: "launch-fixture"}
}

func assertProbedLaunch(t *testing.T, p *Provider, req domain.RunRequest, selection domain.ProviderSelection, marker, want string) {
	t.Helper()
	r, err := p.Run(context.Background(), req, nil)
	if err != nil || r.State != domain.RunSucceeded || r.AcceptedAt == nil || r.Provider == nil || r.Provider.Selection != selection {
		t.Fatalf("run of probed executable: %+v, %v; want %+v", r, err, selection)
	}
	if got, err := os.ReadFile(marker); err != nil || string(got) != want {
		t.Fatalf("launch marker = %q, %v; want %q", got, err, want)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
}

func assertLaunchWithheld(t *testing.T, r domain.ExecutionReceipt, err error, marker string) {
	t.Helper()
	if !errors.Is(err, domain.Unavailable) || r.State != domain.RunNotStarted || r.AcceptedAt != nil || r.Provider != nil {
		t.Errorf("run after update: state=%s accepted=%t evidence=%+v error=%v; want launch refused", r.State, r.AcceptedAt != nil, r.Provider, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("fixture received the MCP token, marker stat=%v", err)
	}
}

func TestProviderKeepsLaunchedPackageVersionAfterReprobe(t *testing.T) {
	ctx := context.Background()
	t.Setenv("CODEX_HOME", t.TempDir())
	path := fixture(t, "codex", "ok")
	p := New(filepath.Join(t.TempDir(), "no-pi"), path, t.TempDir())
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
	p := New("", "", t.TempDir())
	got := p.candidates(context.Background(), "codex", []string{first, alias, second, first}, true)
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
