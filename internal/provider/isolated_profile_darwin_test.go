package provider

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDarwinIsolatedProfileReadOnlyRoot(t *testing.T) {
	if _, err := os.Stat("/usr/bin/sandbox-exec"); err != nil {
		t.Skip("sandbox-exec unavailable")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, "live-project")
	readOnly := filepath.Join(dir, "read-only")
	scratch := filepath.Join(dir, "scratch")
	sibling := filepath.Join(dir, "sibling")
	for _, d := range []string{source, readOnly, scratch, sibling} {
		if err := os.Mkdir(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(readOnly, "app.txt"), []byte("readable"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sibling, "secret.txt"), []byte("do not read"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "app.txt"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
	script := strings.Join([]string{
		"set -e",
		`bytes=$(/bin/cat ` + quote(filepath.Join(readOnly, "app.txt")) + `)`,
		`[ "$bytes" = "readable" ] || exit 11`,
		`if (/bin/rm -f ` + quote(filepath.Join(readOnly, "app.txt")) + ` 2>/dev/null); then exit 12; fi`,
		`if (printf bad > ` + quote(filepath.Join(readOnly, "new.txt")) + ` 2>/dev/null); then exit 13; fi`,
		`if (/bin/cat ` + quote(filepath.Join(source, "app.txt")) + ` >/dev/null 2>&1); then exit 14; fi`,
		`if (/bin/cat ` + quote(filepath.Join(sibling, "secret.txt")) + ` >/dev/null 2>&1); then exit 15; fi`,
		`printf ok > ` + quote(filepath.Join(scratch, "done.txt")),
	}, "; ")
	profile := darwinIsolatedProfile("/bin/sh", []string{readOnly}, []string{scratch}, []string{source, sibling})
	cmd := exec.Command("/usr/bin/sandbox-exec", "-p", profile, "/bin/sh", "-c", script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("isolated profile probe failed: %v\n%s", err, out)
	}
}
