//go:build unix

package workspacefs

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodingWorktreePreservesSourceAndDirtyOutput(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	source, private := t.TempDir(), t.TempDir()
	must(t, os.Chmod(private, 0700))
	run := func(path string, args ...string) string {
		t.Helper()
		out, err := git(ctx, path, args...)
		must(t, err)
		return strings.TrimSpace(out)
	}
	run(source, "init", "--initial-branch=source")
	run(source, "config", "user.email", "fixture@example.invalid")
	run(source, "config", "user.name", "Fixture")
	must(t, os.WriteFile(filepath.Join(source, "document"), []byte("first\n"), 0600))
	must(t, os.WriteFile(filepath.Join(source, ".gitignore"), []byte("ignored\n"), 0600))
	run(source, "add", "document", ".gitignore")
	run(source, "commit", "-m", "base")
	base := run(source, "rev-parse", "HEAD")
	must(t, os.WriteFile(filepath.Join(source, "document"), []byte("second\n"), 0600))
	run(source, "add", "document")
	run(source, "commit", "-m", "second")
	head := run(source, "rev-parse", "HEAD")
	must(t, os.WriteFile(filepath.Join(source, "document"), []byte("staged user work\n"), 0600))
	run(source, "add", "document")
	must(t, os.WriteFile(filepath.Join(source, "document"), []byte("unstaged user work\n"), 0600))
	index := run(source, "ls-files", "-s")
	working, err := CreateWorktree(ctx, source, private, "attempt1", base)
	must(t, err)
	if working.BaseCommit != base || run(working.Path, "rev-parse", "HEAD") != base || run(working.Path, "rev-parse", "--abbrev-ref", "HEAD") != "HEAD" {
		t.Fatalf("unexpected checkout: %+v", working)
	}
	if got, err := CreateWorktree(ctx, source, private, "attempt1", base); err != nil || got != working {
		t.Fatalf("retry=%+v, %v", got, err)
	}
	for _, name := range []string{"ignored", "untracked", "document"} {
		path := filepath.Join(working.Path, name)
		must(t, os.WriteFile(path, []byte("dirty output\n"), 0600))
		if err := ReleaseWorktree(ctx, source, private, "attempt1", working); !errors.Is(err, ErrWorktreeDirty) {
			t.Fatalf("releasing dirty %s failed to preserve output: %v", name, err)
		}
		data, err := os.ReadFile(path)
		must(t, err)
		if string(data) != "dirty output\n" {
			t.Fatalf("dirty output=%q", data)
		}
		if name == "document" {
			run(working.Path, "checkout", "--", "document")
		} else {
			must(t, os.Remove(path))
		}
	}
	run(working.Path, "commit", "--allow-empty", "-m", "detached result")
	if err := ReleaseWorktree(ctx, source, private, "attempt1", working); !errors.Is(err, ErrWorktreeDirty) {
		t.Fatalf("release did not protect detached commit: %v", err)
	}
	if got := run(working.Path, "rev-parse", "HEAD"); got == base {
		t.Fatal("detached result was lost")
	}
	run(working.Path, "reset", "--hard", base)
	must(t, ReleaseWorktree(ctx, source, private, "attempt1", working))
	must(t, ReleaseWorktree(ctx, source, private, "attempt1", working))
	if _, err := os.Stat(working.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("worktree still present: %v", err)
	}
	if run(source, "rev-parse", "HEAD") != head || run(source, "rev-parse", "--abbrev-ref", "HEAD") != "source" || run(source, "ls-files", "-s") != index {
		t.Fatal("source branch or source index changed")
	}
	data, err := os.ReadFile(filepath.Join(source, "document"))
	must(t, err)
	if string(data) != "unstaged user work\n" {
		t.Fatalf("source bytes=%q", data)
	}
}

func TestPhysicalRootKeyAndPresence(t *testing.T) {
	r, dir := fixture(t)
	alias := filepath.Join(t.TempDir(), "alias")
	must(t, os.Symlink(dir, alias))
	canonical, key, identity, err := ResolveRoot(alias)
	must(t, err)
	_, direct, _, err := ResolveRoot(dir)
	must(t, err)
	if canonical != dir || direct != key || !os.SameFile(identity, trustedInfo(t, dir)) {
		t.Fatalf("physical root=%q %q, direct=%q", canonical, key, direct)
	}
	if _, present, err := r.ObserveBytes(context.Background(), "missing", fixtureByteBudget); err != nil || present {
		t.Fatalf("missing=%v, %v", present, err)
	}
	must(t, os.WriteFile(filepath.Join(dir, "empty"), nil, 0600))
	if snapshot, present, err := r.ObserveBytes(context.Background(), "empty", fixtureByteBudget); err != nil || !present || snapshot.SHA256 != digest("") {
		t.Fatalf("empty=%+v %v, %v", snapshot, present, err)
	}
	must(t, os.Symlink("missing", filepath.Join(dir, "broken")))
	if _, present, err := r.ObserveBytes(context.Background(), "broken", fixtureByteBudget); err == nil || present {
		t.Fatalf("broken link=%v,%v", present, err)
	}
}
