package workspacefs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeWorktreeGitBinding(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			f := newPinnedVerificationFixture(t, format)
			base := f.worktree.BaseCommit
			common := filepath.Join(f.source, ".git")
			source, err := bindNativeGitSource(t.Context(), f.source, f.worktree.Path, base)
			must(t, err)
			if source.common != common {
				t.Fatalf("common directory = %q, want %q", source.common, common)
			}
			for _, root := range source.roots {
				if filepath.Dir(root) != filepath.Join(common, "objects") || filepath.Base(root) == "info" {
					t.Fatalf("unrelated metadata would be mounted: %q", root)
				}
			}

			nested, err := CreateWorktree(t.Context(), f.worktree.Path, f.worktrees, "nested", base)
			must(t, err)
			source, err = bindNativeGitSource(t.Context(), f.worktree.Path, nested.Path, base)
			must(t, err)
			if source.common != common {
				t.Fatalf("linked source points to %q, want %q", source.common, common)
			}

			marker := filepath.Join(f.worktree.Path, ".git")
			original, err := os.ReadFile(marker)
			must(t, err)
			outside := filepath.Join(f.target, "worktrees", "missing")
			must(t, os.WriteFile(marker, []byte("gitdir: "+outside+"\n"), 0600))
			_, err = bindNativeGitSource(t.Context(), f.source, f.worktree.Path, base)
			if !errors.Is(err, ErrRootChanged) || errors.Is(err, os.ErrNotExist) {
				t.Fatalf("foreign worktree registration followed before authorization: %v", err)
			}
			must(t, os.WriteFile(marker, original, 0600))

			_, err = bindNativeGitSource(t.Context(), f.source, f.worktree.Path, strings.Repeat("0", len(base)))
			if !errors.Is(err, ErrWorktreeDirty) {
				t.Fatalf("accepted displaced detached HEAD: %v", err)
			}
			file := filepath.Join(common, "objects", "info", "alternates")
			must(t, os.WriteFile(file, []byte(f.target+"\n"), 0600))
			_, err = bindNativeGitSource(t.Context(), f.source, f.worktree.Path, base)
			if !errors.Is(err, ErrWorktreeUnavailable) {
				t.Fatalf("accepted mutable source alternate: %v", err)
			}
			must(t, os.Remove(file))
			must(t, os.Symlink(f.target, filepath.Join(common, "objects", "pack", "fixture.idx")))
			_, err = bindNativeGitSource(t.Context(), f.source, f.worktree.Path, base)
			if !errors.Is(err, ErrWorktreeUnavailable) {
				t.Fatalf("accepted a symlink in source objects: %v", err)
			}
		})
	}
}
