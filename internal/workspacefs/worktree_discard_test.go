//go:build unix

package workspacefs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestWorktreeDiscardResumesMovedTreeAndKeepsReplacement(t *testing.T) {
	ctx := context.Background()
	source, private := reviewRepository(t)
	attempt, err := CreateWorktree(ctx, source, private, "attempt", "")
	must(t, err)
	outside := filepath.Join(t.TempDir(), "outside.txt")
	writeWorktreeFile(t, filepath.Dir(outside), filepath.Base(outside), "keep outside\n")
	writeWorktreeFile(t, attempt.Path, "ignored.txt", "remove ignored\n")
	writeWorktreeFile(t, attempt.Path, "untracked.txt", "remove untracked\n")
	must(t, os.Symlink(outside, filepath.Join(attempt.Path, "outside-link")))

	preview, err := InspectWorktreeDiscard(ctx, source, private, "attempt", attempt)
	must(t, err)
	if !slices.Contains(preview.Paths, "ignored.txt") || !slices.Contains(preview.Paths, "outside-link") {
		t.Fatalf("discard preview omitted contents: %+v", preview)
	}
	stale := preview.Target
	writeWorktreeFile(t, attempt.Path, "ignored.txt", "changed ignored\n")
	if err := PrepareWorktreeDiscard(ctx, source, private, "attempt", attempt, stale); !errors.Is(err, ErrWorktreeDiscardChanged) {
		t.Fatalf("stale confirmation moved the worktree: %v", err)
	}
	preview, err = InspectWorktreeDiscard(ctx, source, private, "attempt", attempt)
	must(t, err)
	quarantine := filepath.Join(private, ".discard-attempt")
	must(t, os.Rename(attempt.Path, quarantine))
	must(t, PrepareWorktreeDiscard(ctx, source, private, "attempt", attempt, preview.Target))
	must(t, PrepareWorktreeDiscard(ctx, source, private, "attempt", attempt, preview.Target))

	must(t, os.Mkdir(attempt.Path, 0700))
	writeWorktreeFile(t, attempt.Path, "replacement.txt", "unrelated new directory\n")
	must(t, os.Remove(filepath.Join(quarantine, ".git")))
	must(t, FinishWorktreeDiscard(ctx, source, private, "attempt", attempt, preview.Target))
	must(t, FinishWorktreeDiscard(ctx, source, private, "attempt", attempt, preview.Target))
	if refs := reviewGit(t, source, "worktree", "list", "--porcelain"); strings.Contains(refs, quarantine) {
		t.Fatalf("discard left a Git registration: %s", refs)
	}
	if _, err := os.Lstat(quarantine); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("discard left its directory: %v", err)
	}
	for name, want := range map[string]string{outside: "keep outside\n", filepath.Join(attempt.Path, "replacement.txt"): "unrelated new directory\n"} {
		if got, err := os.ReadFile(name); err != nil || string(got) != want {
			t.Fatalf("discard modified unrelated content %s: %q %v", name, got, err)
		}
	}
}

func TestWorktreeDiscardRejectsSwitchedGitAdministration(t *testing.T) {
	ctx := context.Background()
	source, private := reviewRepository(t)
	first, err := CreateWorktree(ctx, source, private, "first", "")
	must(t, err)
	second, err := CreateWorktree(ctx, source, private, "second", "")
	must(t, err)
	otherMarker, err := os.ReadFile(filepath.Join(second.Path, ".git"))
	must(t, err)
	must(t, os.WriteFile(filepath.Join(first.Path, ".git"), otherMarker, 0600))
	if _, err := InspectWorktreeDiscard(ctx, source, private, "first", first); !errors.Is(err, ErrRootChanged) {
		t.Fatalf("a marker pointing at a different attempt was accepted: %v", err)
	}
}
