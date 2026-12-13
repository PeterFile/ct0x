package provider

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

func TestDarwinNonWorktreeSnapshotReadOnlySeatbeltEPERM(t *testing.T) {
	if _, err := os.Stat("/usr/bin/sandbox-exec"); err != nil {
		t.Skip("sandbox-exec unavailable")
	}
	ctx := context.Background()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, "live-project")
	packs := filepath.Join(dir, "packs")
	trees := filepath.Join(dir, "trees")
	scratch := filepath.Join(dir, "scratch")
	sibling := filepath.Join(dir, "sibling")
	for _, d := range []string{source, packs, trees, scratch, sibling} {
		if err := os.Mkdir(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(source, "app.txt"), []byte("frozen snapshot bytes"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sibling, "secret.txt"), []byte("do not read"), 0600); err != nil {
		t.Fatal(err)
	}
	binding := workspacefs.PinnedVerificationBinding{
		Scope:  domain.Scope{ProjectID: "proj", ChannelID: "chan"},
		TaskID: "task", AttemptID: "attempt",
	}
	ref, err := workspacefs.SealPinnedDirectorySnapshot(ctx, source, packs, binding)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "app.txt"), []byte("live mutated after seal"), 0644); err != nil {
		t.Fatal(err)
	}
	tree, err := workspacefs.MaterializePinnedVerification(ctx, packs, trees, ref, binding)
	if err != nil {
		t.Fatal(err)
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
	script := strings.Join([]string{
		"set -e",
		`bytes=$(/bin/cat ` + quote(filepath.Join(tree.Path, "app.txt")) + `)`,
		`[ "$bytes" = "frozen snapshot bytes" ] || exit 11`,
		`if (/bin/rm -f ` + quote(filepath.Join(tree.Path, "app.txt")) + ` 2>/dev/null); then exit 12; fi`,
		`if (printf bad > ` + quote(filepath.Join(tree.Path, "new.txt")) + ` 2>/dev/null); then exit 13; fi`,
		`if (/bin/cat ` + quote(filepath.Join(source, "app.txt")) + ` >/dev/null 2>&1); then exit 14; fi`,
		`if (/bin/cat ` + quote(filepath.Join(sibling, "secret.txt")) + ` >/dev/null 2>&1); then exit 15; fi`,
		`printf ok > ` + quote(filepath.Join(scratch, "done.txt")),
	}, "; ")
	profile := darwinIsolatedProfile("/bin/sh", []string{tree.Path}, []string{scratch}, []string{source, sibling}, false, false)
	cmd := exec.Command("/usr/bin/sandbox-exec", "-p", profile, "/bin/sh", "-c", script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("seatbelt snapshot probe failed: %v\n%s", err, out)
	}
	if err := tree.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(tree.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("tree.Close() did not clean materialized snapshot: %v", err)
	}
}
