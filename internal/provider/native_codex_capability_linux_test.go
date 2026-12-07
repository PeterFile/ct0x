package provider

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func linuxInstalledCodexFixture(t *testing.T) domain.ProviderSelection {
	t.Helper()
	path := os.Getenv("AW_NATIVE_CODEX_EXECUTABLE")
	if path == "" {
		t.Skip("set AW_NATIVE_CODEX_EXECUTABLE to an installed Codex package binary")
	}
	if !filepath.IsAbs(path) {
		t.Fatal("AW_NATIVE_CODEX_EXECUTABLE must be absolute")
	}
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	binding := inspectExecutable("codex", path)
	if binding == nil || binding.version() == "" {
		t.Fatal("installed fixture has no package identity")
	}
	binding.selection.Transport = "app-server"
	binding.selection.ExecutableIdentity = binding.identity("")
	return binding.selection
}

func TestNativeCodexInstalledLinuxCapabilityRejectsIncompatibleCompanion(t *testing.T) {
	selection := linuxInstalledCodexFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
	defer cancel()
	install, err := linuxCodexModeFiles(ctx, selection.Path, selection.Version)
	if err != nil {
		t.Fatal(err)
	}
	root := nativeControlFixtureDir(t)
	host := filepath.Join(root, "home")
	bundle := filepath.Join(host, "packages", "standalone", "releases", "fixture")
	bin := filepath.Join(bundle, "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", host)
	t.Setenv("CODEX_HOME", host)
	program := filepath.Join(bin, "codex")
	helper := filepath.Join(bin, linuxCodexModeName)
	for _, artifact := range []struct {
		file executableFile
		path string
	}{
		{install.main, program},
		{install.helper, helper},
		{install.manifest, filepath.Join(bundle, "codex-package.json")},
	} {
		if err := stageLinuxCodexArtifact(ctx, artifact.file, artifact.path); err != nil {
			t.Fatal(err)
		}
	}
	if readiness := codexInstalledNativeReadiness(ctx, selection.Version, program, ""); !readiness.Ready {
		t.Fatalf("native package below the credential root did not negotiate: %s", readiness.Reason)
	}
	source := filepath.Join(root, "incompatible.go")
	if err := os.WriteFile(source, []byte(`package main

import (
	"io"
	"os"
)

func main() {
	var preface [24]byte
	if _, err := io.ReadFull(os.Stdin, preface[:]); err == nil {
		_, _ = io.WriteString(os.Stdout, "fixture-not-http2")
	}
}
`), 0600); err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(root, "incompatible")
	build := exec.CommandContext(ctx, "go", "build", "-o", fake, source)
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build isolated fixture: %v, %s", err, output)
	}
	if err := os.Rename(fake, helper); err != nil {
		t.Fatal(err)
	}
	if _, err := linuxCodexModeFiles(ctx, program, selection.Version); err != nil {
		t.Fatalf("the negative control must reach the protected protocol: %v", err)
	}
	if readiness := codexInstalledNativeReadiness(ctx, selection.Version, program, ""); readiness.Ready {
		t.Fatal("a same-name executable without the helper protocol passed")
	}
}
