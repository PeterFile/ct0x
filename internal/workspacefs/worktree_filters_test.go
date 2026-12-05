//go:build unix

package workspacefs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestWorktreeGlobalLFSOnlyRefusesSelectedPaths(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg"))
	marker := filepath.Join(home, "filter-ran")
	t.Setenv("AW_TEST_GIT_FILTER_MARKER", marker)
	driver := filepath.Join(home, "fixture-lfs")
	must(t, os.WriteFile(driver, []byte("#!/bin/sh\nprintf invoked >> \"$AW_TEST_GIT_FILTER_MARKER\"\nexit 1\n"), 0700))
	for _, setting := range []string{"filter.lfs.clean", "filter.lfs.smudge", "filter.lfs.process"} {
		reviewGit(t, home, "config", "--global", setting, driver)
	}
	reviewGit(t, home, "config", "--global", "filter.lfs.required", "true")
	t.Cleanup(func() {
		if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("external Git LFS fixture was invoked: %v", err)
		}
	})

	t.Run("idle global configuration", func(t *testing.T) {
		source, private := reviewRepository(t)
		attempt, err := CreateWorktree(ctx, source, private, "attempt", "")
		must(t, err)
		writeWorktreeFile(t, attempt.Path, "accepted file.txt", "regular Git content\n")
		preview, err := PreviewWorktree(ctx, source, private, "attempt", attempt)
		must(t, err)
		commit, err := PrepareWorktreeCommit(ctx, source, private, "attempt", attempt, reviewApplication(preview.Branch, preview.BaseCommit, preview.Tree))
		must(t, err)
		must(t, ApplyWorktreeCommit(ctx, source, preview.Branch, preview.BaseCommit, commit))
		must(t, ReleaseAppliedWorktree(ctx, source, private, "attempt", attempt, commit))
	})

	t.Run("base tree", func(t *testing.T) {
		source, private := reviewRepository(t)
		writeWorktreeFile(t, source, ".gitattributes", "[attr]large-file filter=lfs\n*.bin large-file\n")
		writeWorktreeFile(t, source, "reviewed.bin", "synthetic Git LFS fixture\n")
		reviewGit(t, source, "add", ".gitattributes", "reviewed.bin")
		reviewGit(t, source, "commit", "-m", "base selects Git LFS")
		if _, err := CreateWorktree(ctx, source, private, "attempt", ""); !errors.Is(err, ErrWorktreeLFS) {
			t.Fatalf("base tree selecting LFS: %v", err)
		}
		if _, err := os.Stat(filepath.Join(private, "attempt")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("registered a forbidden checkout: %v", err)
		}
	})

	t.Run("live untracked", func(t *testing.T) {
		source, private := reviewRepository(t)
		attempt, err := CreateWorktree(ctx, source, private, "attempt", "")
		must(t, err)
		writeWorktreeFile(t, attempt.Path, ".gitattributes", "*.bin filter=lfs\n")
		writeWorktreeFile(t, attempt.Path, "new asset.bin", "synthetic untracked fixture\n")
		if _, err := PreviewWorktree(ctx, source, private, "attempt", attempt); !errors.Is(err, ErrWorktreeLFS) {
			t.Fatalf("untracked LFS path: %v", err)
		}
	})

	t.Run("proposed tree without ignored override", func(t *testing.T) {
		source, private := reviewRepository(t)
		attempt, err := CreateWorktree(ctx, source, private, "attempt", "")
		must(t, err)
		writeWorktreeFile(t, attempt.Path, ".gitignore", "assets/.gitattributes\n")
		writeWorktreeFile(t, attempt.Path, ".gitattributes", "*.bin filter=lfs\n")
		must(t, os.Mkdir(filepath.Join(attempt.Path, "assets"), 0700))
		writeWorktreeFile(t, attempt.Path, "assets/.gitattributes", "*.bin -filter\n")
		writeWorktreeFile(t, attempt.Path, "assets/new asset.bin", "synthetic reviewed fixture\n")
		must(t, checkWorktreePathLFS(ctx, attempt.Path, ""))
		if _, err := PreviewWorktree(ctx, source, private, "attempt", attempt); !errors.Is(err, ErrWorktreeLFS) {
			t.Fatalf("LFS attribute reintroduced by the proposed tracked tree: %v", err)
		}
	})

	t.Run("applying a tree created outside review", func(t *testing.T) {
		source, private := reviewRepository(t)
		attempt, err := CreateWorktree(ctx, source, private, "attempt", "")
		must(t, err)
		writeWorktreeFile(t, attempt.Path, ".gitattributes", "*.bin filter=lfs\n")
		writeWorktreeFile(t, attempt.Path, "reviewed.bin", "synthetic Git LFS fixture\n")
		reviewGit(t, attempt.Path, "add", ".gitattributes", "reviewed.bin")
		reviewGit(t, attempt.Path, "commit", "-m", "externally prepared LFS tree")
		commit := reviewGit(t, attempt.Path, "rev-parse", "HEAD")
		err = ApplyWorktreeCommit(ctx, source, "refs/heads/source", attempt.BaseCommit, commit)
		if !errors.Is(err, ErrWorktreeLFS) || !errors.Is(err, ErrWorktreeUnapplied) {
			t.Fatalf("unsafe apply outcome: %v", err)
		}
		if _, err := os.Stat(filepath.Join(source, "reviewed.bin")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("apply wrote a path selecting LFS: %v", err)
		}
	})
}
