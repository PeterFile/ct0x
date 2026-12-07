package provider

import (
	"bytes"
	"crypto/sha256"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"
)

func linuxLandlockABI(t *testing.T) int {
	t.Helper()
	abi, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if errno != 0 {
		t.Fatalf("Landlock unavailable on Linux kernel: %v", errno)
	}
	var unused unix.LandlockRulesetAttr
	_ = unsafe.Sizeof(unused)
	return int(abi)
}

func TestLinuxIsolatedCommandKernelBoundaries(t *testing.T) {
	_ = linuxLandlockABI(t)
	base := canonicalPath(t.TempDir())
	home := filepath.Join(base, "home")
	sshDir := filepath.Join(home, ".ssh")
	siblings := filepath.Join(base, "siblings")
	readDir := filepath.Join(base, "read-only")
	writeDir := filepath.Join(base, "writable")
	authDir := filepath.Join(base, "auth-host")
	for _, d := range []string{sshDir, siblings, readDir, writeDir, authDir} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	sshSecret := filepath.Join(sshDir, "id_rsa")
	if err := os.WriteFile(sshSecret, []byte("PRIVATE-SSH-KEY"), 0600); err != nil {
		t.Fatal(err)
	}
	authFile := filepath.Join(authDir, "auth.json")
	authBytes := []byte(`{"token":"synthetic-secret"}`)
	if err := os.WriteFile(authFile, authBytes, 0600); err != nil {
		t.Fatal(err)
	}
	authBefore := sha256.Sum256(authBytes)
	siblingFile := filepath.Join(siblings, "secret.txt")
	if err := os.WriteFile(siblingFile, []byte("sibling-secret"), 0600); err != nil {
		t.Fatal(err)
	}
	readOnlyFile := filepath.Join(readDir, "project.txt")
	if err := os.WriteFile(readOnlyFile, []byte("project-data\n"), 0600); err != nil {
		t.Fatal(err)
	}
	writtenFile := filepath.Join(writeDir, "output.txt")

	cmd := isolatedCommand("/bin/sh", []string{
		"-c", `
if cat "$1" 2>/dev/null; then exit 51; fi
if cat "$2" 2>/dev/null; then exit 52; fi
if (printf mutated > "$3") 2>/dev/null; then exit 53; fi
if (printf mutated > "$4") 2>/dev/null; then exit 54; fi
if (printf mutated > "$5/escape.txt") 2>/dev/null; then exit 55; fi
IFS= read -r ro < "$6" || exit 56
[ "$ro" = "project-data" ] || exit 57
printf ok > "$7" || exit 58
`, "fixture", sshSecret, siblingFile, authFile, readOnlyFile, siblings, readOnlyFile, writtenFile,
	}, []string{readDir, authFile}, []string{writeDir}, []string{authDir, authFile, readDir})
	cmd.Dir = writeDir
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home, "TMPDIR=" + writeDir, "LC_ALL=C"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("linux isolatedCommand boundary check failed: %v\n%s", err, out)
	}
	if got, err := os.ReadFile(writtenFile); err != nil || string(got) != "ok" {
		t.Fatalf("writable file mismatch: %q, %v", got, err)
	}
	if got, err := os.ReadFile(authFile); err != nil || sha256.Sum256(got) != authBefore || !bytes.Equal(got, authBytes) {
		t.Fatalf("host auth.json was altered: %v", err)
	}
}

func TestLinuxPiProbeIsolatedCommandKernelBoundaries(t *testing.T) {
	abi := linuxLandlockABI(t)
	base := canonicalPath(t.TempDir())
	home := filepath.Join(base, "home")
	sshDir := filepath.Join(home, ".ssh")
	source := filepath.Join(base, "pi-source")
	probeDir := filepath.Join(base, "probe")
	siblings := filepath.Join(base, "siblings")
	for _, d := range []string{sshDir, source, probeDir, siblings} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	sshSecret := filepath.Join(sshDir, "id_rsa")
	if err := os.WriteFile(sshSecret, []byte("PRIVATE-SSH-KEY"), 0600); err != nil {
		t.Fatal(err)
	}
	authFile := filepath.Join(source, "auth.json")
	authBytes := []byte(`{"provider":{"key":"synthetic"}}`)
	if err := os.WriteFile(authFile, authBytes, 0600); err != nil {
		t.Fatal(err)
	}
	authBefore := sha256.Sum256(authBytes)
	var networkHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		networkHits.Add(1)
		_, _ = io.WriteString(w, "reached")
	}))
	defer server.Close()

	prog, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	writtenFile := filepath.Join(probeDir, "probe-ok.txt")
	cmd := piProbeIsolatedCommand(prog, []string{
		"-test.run=^TestLinuxIsolatedProbeWorkerHelper$", "--",
		sshSecret, authFile, siblings, server.URL, writtenFile,
	}, probeDir, source)
	cmd.Dir = probeDir
	cmd.Env = []string{
		"PATH=/usr/bin:/bin", "HOME=" + home, "TMPDIR=" + probeDir, "LC_ALL=C",
		"GORACE=atexit_sleep_ms=0",
		"AW_LINUX_ISOLATE_HELPER=1",
	}
	if abi >= 4 {
		cmd.Env = append(cmd.Env, "AW_LINUX_EXPECT_OFFLINE=1")
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("linux piProbeIsolatedCommand boundary check failed: %v\n%s", err, out)
	}
	if abi >= 4 && networkHits.Load() != 0 {
		t.Fatalf("offline pi probe reached loopback server %d times", networkHits.Load())
	}
	if got, err := os.ReadFile(authFile); err != nil || sha256.Sum256(got) != authBefore {
		t.Fatalf("pi probe modified auth.json: %v", err)
	}
	if got, err := os.ReadFile(writtenFile); err != nil || string(got) != "ok" {
		t.Fatalf("writable probe dir failed: %q, %v", got, err)
	}
}

func TestLinuxIsolatedProbeWorkerHelper(t *testing.T) {
	if os.Getenv("AW_LINUX_ISOLATE_HELPER") != "1" {
		return
	}
	idx := -1
	for i, arg := range os.Args {
		if arg == "--" {
			idx = i
			break
		}
	}
	if idx < 0 || len(os.Args) < idx+6 {
		os.Exit(70)
	}
	sshSecret, authFile, siblings, targetURL, writtenFile := os.Args[idx+1], os.Args[idx+2], os.Args[idx+3], os.Args[idx+4], os.Args[idx+5]
	if _, err := os.ReadFile(sshSecret); err == nil {
		os.Exit(71)
	}
	if err := os.WriteFile(authFile, []byte("mutated"), 0600); err == nil {
		os.Exit(72)
	}
	if err := os.WriteFile(filepath.Join(siblings, "escape.txt"), []byte("x"), 0600); err == nil {
		os.Exit(73)
	}
	if _, err := os.ReadFile(authFile); err != nil {
		os.Exit(74)
	}
	if os.Getenv("AW_LINUX_EXPECT_OFFLINE") == "1" {
		if resp, err := http.Get(targetURL); err == nil {
			resp.Body.Close()
			os.Exit(75)
		}
	}
	if err := os.WriteFile(writtenFile, []byte("ok"), 0600); err != nil {
		os.Exit(76)
	}
	os.Exit(0)
}
