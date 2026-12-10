//go:build linux || darwin

package provider

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestOrdinaryPiKernelReadBoundary(t *testing.T) {
	if paths := flag.Args(); len(paths) == 2 {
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
		return
	}

	requireProductionOfflineSandbox(t)
	work := canonicalPath(t.TempDir())
	outside := filepath.Join(canonicalPath(t.TempDir()), "ungranted")
	allowed := filepath.Join(work, "granted")
	if err := os.WriteFile(allowed, []byte("allowed fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, []byte("ungranted fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := piIsolatedCommand(program, []string{"-test.v", "-test.run=^TestOrdinaryPiKernelReadBoundary$", "--", allowed, outside},
		[]string{work}, nil, nil, work, "")
	cmd.Dir = work
	cmd.Env = []string{"HOME=" + work, "LANG=C"}
	output, err := cmd.CombinedOutput()
	t.Logf("kernel probe exit=%v\n%s", err, output)
	if err != nil {
		t.Fatal(err)
	}
}
