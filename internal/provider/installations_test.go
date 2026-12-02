package provider

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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
