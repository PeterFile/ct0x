package provider

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
)

func TestDarwinWorktreePrivateTemp(t *testing.T) {
	requireBoundaryOrSkip(t)
	base := canonicalPath(t.TempDir())
	host := filepath.Join(base, "host")
	alias := filepath.Join(base, "host-alias")
	data := filepath.Join(base, "data")
	tree := filepath.Join(data, "tree")
	source := filepath.Join(host, "protected")
	for _, path := range []string{tree, source} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(host, alias); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(tree, ".git")
	outside := filepath.Join(host, "shared.txt")
	protected := filepath.Join(source, "shared.txt")
	for _, path := range []string{marker, outside, protected} {
		if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	shared, err := os.CreateTemp("/tmp", "aw-worktree-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(shared.Name())
	if err := shared.Close(); err != nil {
		t.Fatal(err)
	}
	boundary := &domain.RunBoundary{DataDir: data, ProjectWorkDir: tree, ProtectedHomes: []string{source}, WorktreeMarkers: []string{marker}}
	for _, mode := range []string{"direct", "profile"} {
		t.Run(mode, func(t *testing.T) {
			run := filepath.Join(data, mode)
			private := run
			tmp := alias
			if mode == "profile" {
				private = filepath.Join(run, "profile")
				tmp = private
			}
			if err := os.MkdirAll(private, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(host, filepath.Join(run, "tmp")); err != nil {
				t.Fatal(err)
			}
			t.Setenv("TMPDIR", tmp)
			launch := boundaryLaunch{PolicyDir: run, WritableRoots: []string{private}}
			script := `set -e
if (: >> "$1") 2>/dev/null; then echo "unrelated source writable"; exit 1; fi
if (: >> "$4") 2>/dev/null || (: >> "$5") 2>/dev/null; then echo "shared temp writable"; exit 5; fi
if (: >> "$2") 2>/dev/null; then echo "protected source writable"; exit 2; fi
if (: >> .git) 2>/dev/null; then echo "marker writable"; exit 3; fi
case "$TMPDIR" in "$3"|"$3"/*) ;; *) echo "temporary directory outside run"; exit 4;; esac
file=$(mktemp "$TMPDIR/check.XXXXXXXX")
echo private > "$file"
cat "$file" > created
cat created`
			out, err := runSandboxedShell(t, boundary, launch, tree, script, outside, protected, private, shared.Name(), canonicalPath(shared.Name()))
			if err != nil || out != "private\n" {
				t.Fatalf("worktree temporary storage: %q, %v", out, err)
			}
		})
	}
	t.Run("protected", func(t *testing.T) {
		launch := boundaryLaunch{PolicyDir: source, WritableRoots: []string{source}}
		if _, err := wrapBoundaryCommand(exec.Command("/bin/sh"), boundary, launch); !errors.Is(err, domain.Forbidden) {
			t.Fatalf("protected temp root: %v", err)
		}
	})
	t.Run("ordinary", func(t *testing.T) {
		t.Setenv("TMPDIR", alias)
		ordinary := *boundary
		ordinary.WorktreeMarkers = nil
		_, err := runSandboxedShell(t, &ordinary, boundaryLaunch{}, tree, `[ "$TMPDIR" = "$1" ] && : >> "$2"`, alias, outside)
		if err != nil {
			t.Fatalf("ordinary temporary storage: %v", err)
		}
	})
}
