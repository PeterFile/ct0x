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

func TestReviewWorktreePreviewAndReplay(t *testing.T) {
	ctx := context.Background()
	source, private := reviewRepository(t)
	original := strings.Repeat("unmodified line\n", 45)
	writeWorktreeFile(t, source, "document.txt", original)
	writeWorktreeFile(t, source, "removed.txt", "old\n")
	reviewGit(t, source, "add", ".")
	reviewGit(t, source, "commit", "-m", "documents")

	base, err := ResolveWorktreeBase(ctx, source)
	must(t, err)
	attempt, err := CreateWorktree(ctx, source, private, "attempt", base)
	must(t, err)
	writeWorktreeFile(t, attempt.Path, "document.txt", "staged local version\n")
	reviewGit(t, attempt.Path, "add", "document.txt")
	initialIndex := reviewGit(t, attempt.Path, "ls-files", "-s")
	updated := "beginning\n" + original + "ending\n"
	writeWorktreeFile(t, attempt.Path, "document.txt", updated)
	writeWorktreeFile(t, attempt.Path, "added file.txt", "added\n")
	must(t, os.Remove(filepath.Join(attempt.Path, "removed.txt")))
	reviewGit(t, source, "config", "diff.noprefix", "true")

	preview, err := PreviewWorktree(ctx, source, private, "attempt", attempt)
	must(t, err)
	if preview.Branch != "refs/heads/source" || preview.BaseCommit != base || strings.Count(preview.Patch, "\n@@ ") != 4 {
		t.Fatalf("preview = %+v", preview)
	}
	for _, text := range []string{"+beginning", "+ending", "+added", "deleted file mode", "--- a/document.txt", "+++ b/document.txt"} {
		if !strings.Contains(preview.Patch, text) {
			t.Fatalf("patch missing %s: %s", text, preview.Patch)
		}
	}
	if reviewGit(t, attempt.Path, "ls-files", "-s") != initialIndex {
		t.Fatal("preview changed the real worktree index")
	}
	writeWorktreeFile(t, attempt.Path, "added file.txt", "changed since review\n")
	if _, err := PrepareWorktreeCommit(ctx, source, private, "attempt", attempt, preview.Branch, preview.Tree); !errors.Is(err, ErrWorktreeReviewChanged) {
		t.Fatalf("prepared changed worktree: %v", err)
	}
	writeWorktreeFile(t, attempt.Path, "added file.txt", "added\n")
	commit, err := PrepareWorktreeCommit(ctx, source, private, "attempt", attempt, preview.Branch, preview.Tree)
	must(t, err)
	retry, err := PrepareWorktreeCommit(ctx, source, private, "attempt", attempt, preview.Branch, preview.Tree)
	must(t, err)
	if commit != retry || reviewGit(t, source, "rev-parse", "HEAD") != base || reviewGit(t, source, "rev-parse", commit+"^{tree}") != preview.Tree {
		t.Fatalf("prepare retry=%q, commit=%q", retry, commit)
	}
	if applied, err := WorktreeCommitApplied(ctx, source, preview.Branch, commit); err != nil || applied {
		t.Fatalf("prepare reported application: %t %v", applied, err)
	}
	if err := ReleaseAppliedWorktree(ctx, source, private, "attempt", attempt, commit); !errors.Is(err, ErrWorktreeReviewChanged) {
		t.Fatalf("released unapplied worktree: %v", err)
	}

	reviewGit(t, source, "switch", "-c", "other")
	if err := ApplyWorktreeCommit(ctx, source, preview.Branch, base, commit); !errors.Is(err, ErrWorktreeReviewChanged) {
		t.Fatalf("applied to wrong branch at the same base: %v", err)
	}
	reviewGit(t, source, "switch", "source")
	writeWorktreeFile(t, source, "user.txt", "untracked user work\n")
	if err := ApplyWorktreeCommit(ctx, source, preview.Branch, base, commit); !errors.Is(err, ErrWorktreeDirty) {
		t.Fatalf("applied to dirty source: %v", err)
	}
	must(t, os.Remove(filepath.Join(source, "user.txt")))
	must(t, ApplyWorktreeCommit(ctx, source, preview.Branch, base, commit))
	writeWorktreeFile(t, source, "new-local.txt", "saved after apply\n")
	must(t, ApplyWorktreeCommit(ctx, source, preview.Branch, base, commit))
	if got, err := os.ReadFile(filepath.Join(source, "new-local.txt")); err != nil || string(got) != "saved after apply\n" {
		t.Fatalf("repeat applied over new user data: %q: %v", got, err)
	}
	must(t, os.Remove(filepath.Join(source, "new-local.txt")))
	if got := reviewGit(t, source, "rev-parse", "HEAD"); got != commit {
		t.Fatalf("source head = %q, want %q", got, commit)
	}
	if got, err := os.ReadFile(filepath.Join(source, "document.txt")); err != nil || string(got) != updated {
		t.Fatalf("merged bytes = %q: %v", got, err)
	}
	if err := ReleaseAppliedWorktree(ctx, source, private, "attempt", attempt, commit); !errors.Is(err, ErrWorktreeDirty) {
		t.Fatalf("released independent staged work: %v", err)
	}
	reviewGit(t, attempt.Path, "reset", "--mixed", base)
	writeWorktreeFile(t, attempt.Path, "ignored.txt", "scratch output\n")
	if err := ReleaseAppliedWorktree(ctx, source, private, "attempt", attempt, commit); !errors.Is(err, ErrWorktreeDirty) {
		t.Fatalf("released ignored work: %v", err)
	}
	must(t, os.Remove(filepath.Join(attempt.Path, "ignored.txt")))
	reviewGit(t, source, "commit", "--allow-empty", "-m", "advanced source")
	reviewGit(t, source, "switch", "other")
	if applied, err := WorktreeCommitApplied(ctx, source, preview.Branch, commit); err != nil || !applied {
		t.Fatalf("did not recognize applied commit on unchecked branch: %t %v", applied, err)
	}
	if applied, err := WorktreeCommitApplied(ctx, source, "refs/heads/other", commit); err != nil || applied {
		t.Fatalf("recognized commit on wrong branch: %t %v", applied, err)
	}
	must(t, ReleaseAppliedWorktree(ctx, source, private, "attempt", attempt, commit))
	must(t, ReleaseAppliedWorktree(ctx, source, private, "attempt", attempt, commit))
	if _, err := os.Stat(attempt.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("attempt still present: %v", err)
	}
	if refs := reviewGit(t, source, "for-each-ref", "--format=%(refname)", "refs/agent-workspace/worktree-review/"); refs != "" {
		t.Fatalf("prepared snapshot still pinned: %q", refs)
	}
}

func TestApplyWorktreeCommitPreservesIgnoredCollision(t *testing.T) {
	ctx := context.Background()
	source, private := reviewRepository(t)
	base, err := ResolveWorktreeBase(ctx, source)
	must(t, err)
	attempt, err := CreateWorktree(ctx, source, private, "attempt", base)
	must(t, err)
	writeWorktreeFile(t, attempt.Path, "collision.txt", "reviewed contents\n")
	preview, err := PreviewWorktree(ctx, source, private, "attempt", attempt)
	must(t, err)
	commit, err := PrepareWorktreeCommit(ctx, source, private, "attempt", attempt, preview.Branch, preview.Tree)
	must(t, err)
	writeWorktreeFile(t, source, ".git/info/exclude", "collision.txt\n")
	writeWorktreeFile(t, source, "collision.txt", "ignored user contents\n")
	if err := ApplyWorktreeCommit(ctx, source, preview.Branch, base, commit); err == nil {
		t.Fatal("a fast-forward overwrote an ignored user file")
	}
	if got, err := os.ReadFile(filepath.Join(source, "collision.txt")); err != nil || string(got) != "ignored user contents\n" {
		t.Fatalf("source contents = %q: %v", got, err)
	}
	if head := reviewGit(t, source, "rev-parse", "HEAD"); head != base {
		t.Fatalf("source head = %q, want %q", head, base)
	}
}

func TestReleaseAppliedWorktreeRepairsInterruptedRemoval(t *testing.T) {
	ctx := context.Background()
	source, private := reviewRepository(t)
	attempt, err := CreateWorktree(ctx, source, private, "attempt", "")
	must(t, err)
	writeWorktreeFile(t, attempt.Path, "reviewed.txt", "approved\n")
	preview, err := PreviewWorktree(ctx, source, private, "attempt", attempt)
	must(t, err)
	commit, err := PrepareWorktreeCommit(ctx, source, private, "attempt", attempt, preview.Branch, preview.Tree)
	must(t, err)
	must(t, ApplyWorktreeCommit(ctx, source, preview.Branch, attempt.BaseCommit, commit))
	reviewGit(t, attempt.Path, "reset", "--mixed", commit)
	must(t, os.RemoveAll(attempt.Path))
	if records := reviewGit(t, source, "worktree", "list", "--porcelain"); !strings.Contains(records, attempt.Path) {
		t.Fatalf("interrupted removal fixture lost the Git registration: %q", records)
	}
	must(t, ReleaseAppliedWorktree(ctx, source, private, "attempt", attempt, commit))
	if records := reviewGit(t, source, "worktree", "list", "--porcelain"); strings.Contains(records, attempt.Path) {
		t.Fatalf("interrupted removal left an orphan registration: %q", records)
	}
}

func TestWorktreeRejectsInvalidRootAndExternalFilter(t *testing.T) {
	ctx := context.Background()
	source, private := reviewRepository(t)
	nested := filepath.Join(source, "nested")
	must(t, os.Mkdir(nested, 0700))
	if _, err := ResolveWorktreeBase(ctx, nested); !errors.Is(err, ErrWorktreeUnavailable) {
		t.Fatalf("resolved unauthorized Git ancestor: %v", err)
	}
	if _, err := CreateWorktree(ctx, nested, private, "nested", ""); !errors.Is(err, ErrWorktreeUnavailable) {
		t.Fatalf("created checkout of unauthorized Git ancestor: %v", err)
	}
	writeWorktreeFile(t, nested, ".git", "invalid git metadata\n")
	if _, err := ResolveWorktreeBase(ctx, nested); err == nil || errors.Is(err, ErrWorktreeUnavailable) {
		t.Fatalf("treated invalid exact-root Git metadata as no Git: %v", err)
	}
	if _, err := ResolveWorktreeBase(ctx, t.TempDir()); !errors.Is(err, ErrWorktreeUnavailable) {
		t.Fatalf("no Git directory: %v", err)
	}
	base, err := ResolveWorktreeBase(ctx, source)
	must(t, err)
	reviewGit(t, source, "config", "filter.fixture.clean", "cat")
	if _, err := CreateWorktree(ctx, source, private, "attempt", base); !errors.Is(err, ErrWorktreeFilters) {
		t.Fatalf("created worktree with an external filter: %v", err)
	}
	reviewGit(t, source, "config", "--unset", "filter.fixture.clean")
	attempt, err := CreateWorktree(ctx, source, private, "attempt", base)
	must(t, err)
	reviewGit(t, source, "config", "extensions.worktreeConfig", "true")
	reviewGit(t, attempt.Path, "config", "--worktree", "filter.fixture.process", "cat")
	if _, err := PreviewWorktree(ctx, source, private, "attempt", attempt); !errors.Is(err, ErrWorktreeFilters) {
		t.Fatalf("staged with an attempt-local external filter: %v", err)
	}
}

func TestCreateWorktreeHydratesRegisteredCheckoutAfterCheckingLocalConfig(t *testing.T) {
	ctx := context.Background()
	source, private := reviewRepository(t)
	base, err := ResolveWorktreeBase(ctx, source)
	must(t, err)
	path := filepath.Join(private, "attempt")
	reviewGit(t, source, "worktree", "add", "--no-checkout", "--detach", "--", path, base)
	reviewGit(t, source, "config", "extensions.worktreeConfig", "true")
	reviewGit(t, path, "config", "--worktree", "filter.fixture.process", "cat")
	if _, err := CreateWorktree(ctx, source, private, "attempt", base); !errors.Is(err, ErrWorktreeFilters) {
		t.Fatalf("hydrated checkout with a worktree-local filter: %v", err)
	}
	if _, err := os.Stat(filepath.Join(path, ".gitignore")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("checkout ran after the failed filter check: %v", err)
	}
	reviewGit(t, path, "config", "--worktree", "--unset", "filter.fixture.process")
	attempt, err := CreateWorktree(ctx, source, private, "attempt", base)
	must(t, err)
	if got, err := os.ReadFile(filepath.Join(attempt.Path, ".gitignore")); err != nil || string(got) != "ignored.txt\n" {
		t.Fatalf("hydrated file = %q: %v", got, err)
	}
}

func TestPreviewWorktreeCapsPatchSize(t *testing.T) {
	ctx := context.Background()
	source, private := reviewRepository(t)
	attempt, err := CreateWorktree(ctx, source, private, "attempt", "")
	must(t, err)
	writeWorktreeFile(t, attempt.Path, "large.txt", strings.Repeat("line\n", 250000))
	if _, err := PreviewWorktree(ctx, source, private, "attempt", attempt); !errors.Is(err, ErrWorktreePatchTooLarge) {
		t.Fatalf("oversized preview error = %v", err)
	}
}

func TestReadOnlyWorktreePreviewDoesNotPublishObjects(t *testing.T) {
	ctx := context.Background()
	source := filepath.Join(t.TempDir(), `source:review"and\markup`)
	must(t, os.Mkdir(source, 0700))
	private := newReviewRepository(t, source)
	attempt, err := CreateWorktree(ctx, source, private, "attempt", "")
	must(t, err)
	file := filepath.Join(attempt.Path, "fresh.txt")
	approved := "unique approved content\n"
	writeWorktreeFile(t, attempt.Path, "fresh.txt", approved)
	approvedBlob := reviewGit(t, attempt.Path, "hash-object", file)
	preview, err := PreviewWorktree(ctx, source, private, "attempt", attempt)
	must(t, err)
	if !strings.Contains(preview.Patch, "+unique approved content") {
		t.Fatalf("preview omitted the temporary blob: %s", preview.Patch)
	}
	assertMissingWorktreeObject(t, source, approvedBlob)
	assertMissingWorktreeObject(t, source, preview.Tree)
	writeWorktreeFile(t, attempt.Path, "fresh.txt", "unique stale content\n")
	staleBlob := reviewGit(t, attempt.Path, "hash-object", file)
	if _, err := PrepareWorktreeCommit(ctx, source, private, "attempt", attempt, preview.Branch, preview.Tree); !errors.Is(err, ErrWorktreeReviewChanged) {
		t.Fatalf("stale preparation: %v", err)
	}
	assertMissingWorktreeObject(t, source, staleBlob)
	writeWorktreeFile(t, attempt.Path, "fresh.txt", approved)
	commit, err := PrepareWorktreeCommit(ctx, source, private, "attempt", attempt, preview.Branch, preview.Tree)
	must(t, err)
	if got := reviewGit(t, source, "cat-file", "blob", approvedBlob); got != strings.TrimSpace(approved) {
		t.Fatalf("approved blob contents = %q", got)
	}
	assertMissingWorktreeObject(t, source, staleBlob)
	if active, err := WorktreeApplyUnstarted(ctx, source, preview.Branch, preview.BaseCommit, commit); err != nil || !active {
		t.Fatalf("prepared but unapplied review proof = %t: %v", active, err)
	}
	must(t, DropPreparedWorktreeCommit(ctx, source, "attempt", commit))
	must(t, DropPreparedWorktreeCommit(ctx, source, "attempt", commit))
	if ref, err := readWorktreeRef(ctx, source, reviewWorktreeRef("attempt", preview.Tree)); err != nil || ref != "" {
		t.Fatalf("unapplied ref = %q, %v", ref, err)
	}
	if head := reviewGit(t, source, "rev-parse", "HEAD"); head != preview.BaseCommit {
		t.Fatalf("prepare or pin cleanup moved source HEAD: %s", head)
	}
}

func assertMissingWorktreeObject(t *testing.T, path, oid string) {
	t.Helper()
	_, err := git(context.Background(), path, "cat-file", "-e", oid)
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Fatalf("expected %s absent from original Git object database: %v", oid, err)
	}
}

func TestFindPreparedWorktreeCommitChecksExactTreeAndParent(t *testing.T) {
	ctx := context.Background()
	source, private := reviewRepository(t)
	attempt, err := CreateWorktree(ctx, source, private, "attempt", "")
	must(t, err)
	writeWorktreeFile(t, attempt.Path, "reviewed.txt", "reviewed change\n")
	preview, err := PreviewWorktree(ctx, source, private, "attempt", attempt)
	must(t, err)
	find := func() (string, error) {
		return FindPreparedWorktreeCommit(ctx, source, "attempt", preview.BaseCommit, preview.Tree)
	}
	if got, err := find(); err != nil || got != "" {
		t.Fatalf("missing pin = %q, %v", got, err)
	}
	commit, err := PrepareWorktreeCommit(ctx, source, private, "attempt", attempt, preview.Branch, preview.Tree)
	must(t, err)
	if got, err := find(); err != nil || got != commit {
		t.Fatalf("valid pin = %q, %v; want %s", got, err, commit)
	}
	ref := reviewWorktreeRef("attempt", preview.Tree)
	for _, c := range []struct{ name, tree, parent string }{
		{"parent", preview.Tree, commit},
		{"tree", preview.BaseCommit + "^{tree}", preview.BaseCommit},
	} {
		t.Run(c.name, func(t *testing.T) {
			other := reviewGit(t, source, "commit-tree", c.tree, "-p", c.parent, "-m", "different content identity")
			reviewGit(t, source, "update-ref", ref, other)
			if got, err := find(); !errors.Is(err, ErrWorktreeReviewChanged) || got != "" {
				t.Fatalf("mismatched pin = %q, %v", got, err)
			}
			if current := reviewGit(t, source, "rev-parse", ref); current != other {
				t.Fatalf("lookup changed the mismatched ref: %s", current)
			}
		})
	}
}

func reviewRepository(t *testing.T) (string, string) {
	t.Helper()
	source := t.TempDir()
	return source, newReviewRepository(t, source)
}

func newReviewRepository(t *testing.T, source string) string {
	t.Helper()
	private := t.TempDir()
	must(t, os.Chmod(private, 0700))
	reviewGit(t, source, "init", "--initial-branch=source")
	reviewGit(t, source, "config", "user.email", "fixture@example.invalid")
	reviewGit(t, source, "config", "user.name", "Fixture")
	writeWorktreeFile(t, source, ".gitignore", "ignored.txt\n")
	reviewGit(t, source, "add", ".gitignore")
	reviewGit(t, source, "commit", "-m", "base")
	return private
}

func reviewGit(t *testing.T, path string, args ...string) string {
	t.Helper()
	out, err := git(context.Background(), path, args...)
	must(t, err)
	return strings.TrimSpace(out)
}

func writeWorktreeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	must(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0600))
}
