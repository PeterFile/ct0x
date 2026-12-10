//go:build linux || darwin

package provider

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"

	"agentworkspace/internal/domain"
)

func TestOrdinaryPiKernelReadBoundary(t *testing.T) {
	if paths := flag.Args(); len(paths) == 3 {
		body, err := os.ReadFile(paths[0])
		if err != nil || string(body) != "allowed fixture" {
			t.Fatalf("granted read: data=%q err=%v", body, err)
		}
		if _, err := os.Stat(paths[1]); err != nil {
			t.Fatalf("ungranted fixture is not visible: %v", err)
		}
		_, err = os.ReadFile(paths[1])
		var errno syscall.Errno
		_ = errors.As(err, &errno)
		t.Logf("visible ungranted read errno=%d", errno)
		if errno != syscall.EACCES && errno != syscall.EPERM {
			t.Fatalf("ungranted fixture returned %v", err)
		}
		if runtime.GOOS == "linux" {
			_, err := os.ReadFile(paths[2])
			t.Logf("unmounted fixture read: %v", err)
			if !errors.Is(err, syscall.ENOENT) {
				t.Fatalf("unmounted fixture returned %v", err)
			}
		}
		return
	}

	requireProductionOfflineSandbox(t)
	if !ordinaryPiIsolationAvailable() {
		t.Fatal("the ordinary Pi kernel launcher is unavailable")
	}
	work := canonicalPath(t.TempDir())
	dir := canonicalPath(t.TempDir())
	sessionDir := canonicalPath(t.TempDir())
	home := filepath.Join(dir, "profile")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(canonicalPath(t.TempDir()), "visible-ungranted")
	unmounted := filepath.Join(canonicalPath(t.TempDir()), "unmounted")
	allowed := filepath.Join(work, "granted")
	extension := filepath.Join(dir, "fixture.mjs")
	for path, body := range map[string]string{
		allowed: "allowed fixture", outside: "ungranted fixture", unmounted: "unmounted fixture",
		filepath.Join(home, "mcp.json"): "{}", extension: "export {}",
	} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program = canonicalPath(program)
	file, err := executableStat(program)
	if err != nil {
		t.Fatal(err)
	}
	binding := &executableBinding{selection: domain.ProviderSelection{Path: program}, files: []executableFile{file}}
	args := []string{"-test.v", "-test.run=^TestOrdinaryPiKernelReadBoundary$", "--", allowed, outside, unmounted}
	launch, err := prepareOrdinaryPi(t.Context(), binding, domain.RunRequest{CWD: work}, args,
		ordinaryPiSpec{dir: dir, home: home, sessionDir: sessionDir, extension: extension}, nativePiOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer launch.close()
	cmd := ordinaryPiVisibleFixture(t, launch.command, work, outside)
	output, err := cmd.CombinedOutput()
	t.Logf("kernel probe exit=%v\n%s", err, output)
	if err != nil {
		t.Fatal(err)
	}
}
