package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const darwinCodexHelperProbe = "AW_TEST_DARWIN_CODEX_HELPER_PROBE"

type darwinCodexHelperCanaries struct {
	Auth, SSH, Workspace, Address string
}

func TestDarwinNativeCodexReadinessRequiresBundledHelper(t *testing.T) {
	dir, err := os.MkdirTemp(os.TempDir(), "cdx-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(bin, "codex")
	if err := os.WriteFile(executable, []byte("#!/bin/sh\nexit 0\n"), 0500); err != nil {
		t.Fatal(err)
	}
	if readiness := codexInstalledNativeReadiness(context.Background(), "ignored", executable, root); readiness.Ready || !strings.Contains(readiness.Reason, "Code Mode") {
		t.Fatalf("missing tool host reported ready: %+v", readiness)
	}
	if err := os.WriteFile(filepath.Join(bin, darwinCodexHelperName), []byte("#!/bin/sh\nexit 0\n"), 0500); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "codex-package.json"), []byte("{}"), 0400); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := checkDarwinCodexCapability(ctx, executable, root); err == nil || !strings.Contains(darwinCodexCapabilityError(err).Message, "暂存") {
		t.Fatalf("same-name process without a helper handshake reported ready: %v", err)
	}
}

func TestDarwinNativeCodexHelperKernelBoundary(t *testing.T) {
	if config := os.Getenv(darwinCodexHelperProbe); config != "" {
		probeDarwinCodexHelperKernel(t, config)
		return
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	host, worktree, scratch := filepath.Join(root, "host"), filepath.Join(root, "checkout"), filepath.Join(root, "scratch")
	for _, dir := range []string{host, worktree, scratch, filepath.Join(host, ".ssh")} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	canaries := darwinCodexHelperCanaries{
		Auth: filepath.Join(host, "auth.json"), SSH: filepath.Join(host, ".ssh", "id_fixture"),
		Workspace: filepath.Join(worktree, "helper-proof"), Address: listener.Addr().String(),
	}
	for _, path := range []string{canaries.Auth, canaries.SSH} {
		if err := os.WriteFile(path, []byte("synthetic-host-canary"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"OPENAI_API_KEY", "HTTPS_PROXY", "CODEX_CA_CERTIFICATE"} {
		t.Setenv(name, "synthetic-control-canary")
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		t.Fatal(err)
	}
	config, err := json.Marshal(canaries)
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := darwinCodexHelperCommand(filepath.Join(root, "helper.sbpl"), executable, scratch,
		"-test.run=^TestDarwinNativeCodexHelperKernelBoundary$", "-test.v", "-test.timeout=8s")
	if err != nil {
		t.Fatal(err)
	}
	cmd.Env = append(cmd.Env, darwinCodexHelperProbe+"="+string(config))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("isolated helper probe: %v\n%s", err, out)
	}
	t.Logf("isolated helper kernel proof:\n%s", out)
	if err := listener.SetDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if conn, err := listener.AcceptTCP(); err == nil {
		_ = conn.Close()
		t.Fatal("helper connected to an unrelated loopback service")
	} else if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(canaries.Auth); err != nil || string(data) != "synthetic-host-canary" {
		t.Fatalf("synthetic authentication canary changed: %v", err)
	}
	if _, err := os.Stat(canaries.Workspace); !os.IsNotExist(err) {
		t.Fatalf("helper changed the worktree: %v", err)
	}
	if _, err := os.Stat(filepath.Join(scratch, "allowed")); err != nil {
		t.Fatalf("helper did not write its own scratch: %v", err)
	}
}

func probeDarwinCodexHelperKernel(t *testing.T, config string) {
	var canaries darwinCodexHelperCanaries
	if err := json.Unmarshal([]byte(config), &canaries); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"OPENAI_API_KEY", "HTTPS_PROXY", "CODEX_CA_CERTIFICATE", darwinCodexHelperFD} {
		if _, ok := os.LookupEnv(name); ok {
			t.Errorf("helper inherited %s", name)
		}
	}
	for _, denied := range []struct {
		name, path string
		flags      int
	}{
		{"host authentication read", canaries.Auth, os.O_RDONLY},
		{"host authentication write", canaries.Auth, os.O_WRONLY},
		{"host SSH read", canaries.SSH, os.O_RDONLY},
		{"worktree write", canaries.Workspace, os.O_WRONLY | os.O_CREATE | os.O_EXCL},
	} {
		file, err := os.OpenFile(denied.path, denied.flags, 0600)
		if file != nil {
			_ = file.Close()
		}
		assertDarwinCodexHelperDenied(t, denied.name, err)
	}
	conn, err := net.DialTimeout("tcp4", canaries.Address, time.Second)
	if conn != nil {
		_ = conn.Close()
	}
	assertDarwinCodexHelperDenied(t, "unrelated loopback connection", err)
	assertDarwinCodexHelperDenied(t, "native tool execution outside the worker gate", exec.Command("/usr/bin/true").Run())
	if err := os.WriteFile(filepath.Join(os.Getenv("TMPDIR"), "allowed"), []byte("ok"), 0600); err != nil {
		t.Fatalf("private scratch write: %v", err)
	}
}

func assertDarwinCodexHelperDenied(t *testing.T, operation string, err error) {
	t.Helper()
	var errno syscall.Errno
	if !errors.As(err, &errno) || (errno != syscall.EPERM && errno != syscall.EACCES) {
		t.Errorf("%s: expected a kernel permission error, got %v", operation, err)
		return
	}
	t.Logf("%s denied by kernel with errno %d", operation, errno)
}
