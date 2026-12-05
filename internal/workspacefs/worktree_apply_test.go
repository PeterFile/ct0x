//go:build unix

package workspacefs

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestWorktreeApplyPinsTheCheckedOutBranch(t *testing.T) {
	ctx := context.Background()
	source, review, commit := reviewedApplyFixture(t)
	reviewGit(t, source, "switch", "-c", "other")
	stage, index, err := worktreeApplyPaths(ctx, source, review.Branch, review.BaseCommit, commit)
	must(t, err)
	lease, err := lockWorktreeIndex(source, stage, index)
	must(t, err)
	if tx, err := prepareReviewedWorktreeRef(ctx, lease, review.Branch, review.BaseCommit, commit); tx != nil || !errors.Is(err, ErrWorktreeReviewChanged) {
		if tx != nil {
			tx.abort()
		}
		t.Fatalf("prepared an update against the wrong same-base branch: %v", err)
	}
	assertWorktreeRef(t, source, review.Branch, review.BaseCommit)
	assertWorktreeRef(t, source, "refs/heads/other", review.BaseCommit)
	must(t, lease.close(false))

	writeWorktreeFile(t, source, "other.txt", "other branch file\n")
	reviewGit(t, source, "add", "other.txt")
	reviewGit(t, source, "commit", "-m", "other branch")
	other := reviewGit(t, source, "rev-parse", "HEAD")
	reviewGit(t, source, "switch", "source")
	lease, err = lockWorktreeIndex(source, stage, index)
	must(t, err)
	tx, err := prepareReviewedWorktreeRef(ctx, lease, review.Branch, review.BaseCommit, commit)
	must(t, err)
	if out, err := exec.Command("git", "-C", source, "switch", "other").CombinedOutput(); err == nil {
		t.Fatalf("external Git switched branches while worktree apply was prepared: %s", out)
	}
	if status := reviewGit(t, source, "status", "--porcelain"); status != "" {
		t.Fatalf("blocked switch still modified the source index or files: %q", status)
	}
	if head := reviewGit(t, source, "symbolic-ref", "HEAD"); head != review.Branch {
		t.Fatalf("source HEAD changed while locked: %s", head)
	}
	tx.abort()
	must(t, lease.close(false))
	must(t, ApplyWorktreeCommit(ctx, source, review.Branch, review.BaseCommit, commit))
	assertWorktreeRef(t, source, review.Branch, commit)
	assertWorktreeRef(t, source, "refs/heads/other", other)
}

func TestWorktreeApplyRecoversOwnedLocksAfterInterruption(t *testing.T) {
	for _, phase := range []string{"before files", "after files", "after index", "after refs"} {
		t.Run(phase, func(t *testing.T) {
			ctx := context.Background()
			source, review, commit := reviewedApplyFixture(t)
			stage, index, err := worktreeApplyPaths(ctx, source, review.Branch, review.BaseCommit, commit)
			must(t, err)
			lease, err := lockWorktreeIndex(source, stage, index)
			must(t, err)
			tx, err := prepareReviewedWorktreeRef(ctx, lease, review.Branch, review.BaseCommit, commit)
			must(t, err)
			if phase != "before files" {
				must(t, lease.prepareIndex(ctx, review.BaseCommit, commit, review.Tree))
			}
			if phase == "after index" || phase == "after refs" {
				must(t, publishWorktreeIndex(lease.privateIndex(), index))
			}
			if phase == "after refs" {
				must(t, tx.commit())
			} else {
				tx.abort()
				assertWorktreeRef(t, source, review.Branch, review.BaseCommit)
			}
			must(t, lease.owner.Close())
			if _, err := os.Stat(index + ".lock"); err != nil {
				t.Fatalf("crash fixture did not retain an owned Git lock: %v", err)
			}
			if phase == "after refs" {
				must(t, CleanupAppliedWorktreeTransaction(ctx, source, review.Branch, review.BaseCommit, commit))
				must(t, CleanupAppliedWorktreeTransaction(ctx, source, review.Branch, review.BaseCommit, commit))
			} else {
				must(t, ApplyWorktreeCommit(ctx, source, review.Branch, review.BaseCommit, commit))
			}
			assertWorktreeRef(t, source, review.Branch, commit)
			if got, err := os.ReadFile(filepath.Join(source, "reviewed.txt")); err != nil || string(got) != "approved\n" {
				t.Fatalf("resumed file = %q: %v", got, err)
			}
			if status := reviewGit(t, source, "status", "--porcelain"); status != "" {
				t.Fatalf("source is inconsistent after recovery: %q", status)
			}
			if _, err := os.Stat(index + ".lock"); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("Git lock remains after recovery: %v", err)
			}
		})
	}
}

func TestWorktreeApplyPreservesUnknownChangesAndForeignLocks(t *testing.T) {
	ctx := context.Background()
	source, review, commit := reviewedApplyFixture(t)
	stage, index, err := worktreeApplyPaths(ctx, source, review.Branch, review.BaseCommit, commit)
	must(t, err)
	must(t, os.WriteFile(index+".lock", []byte("unrelated Git lock"), 0600))
	if err := ApplyWorktreeCommit(ctx, source, review.Branch, review.BaseCommit, commit); !errors.Is(err, ErrWorktreeUnapplied) {
		t.Fatalf("cannot prove foreign-lock refusal was unapplied: %v", err)
	}
	if data, err := os.ReadFile(index + ".lock"); err != nil || string(data) != "unrelated Git lock" {
		t.Fatalf("foreign lock changed: %q: %v", data, err)
	}
	must(t, os.Remove(index+".lock"))
	lease, err := lockWorktreeIndex(source, stage, index)
	must(t, err)
	must(t, lease.prepareIndex(ctx, review.BaseCommit, commit, review.Tree))
	must(t, lease.close(true))
	writeWorktreeFile(t, source, "reviewed.txt", "different user contents\n")
	reviewGit(t, source, "add", "reviewed.txt")
	writeWorktreeFile(t, source, "reviewed.txt", "approved\n")
	if err := ApplyWorktreeCommit(ctx, source, review.Branch, review.BaseCommit, commit); !errors.Is(err, ErrWorktreeReconcile) || errors.Is(err, ErrWorktreeUnapplied) {
		t.Fatalf("unexpected conflicting-recovery outcome: %v", err)
	}
	assertWorktreeRef(t, source, review.Branch, review.BaseCommit)
	if content := reviewGit(t, source, "show", ":reviewed.txt"); content != "different user contents" {
		t.Fatalf("recovery overwrote independently staged user changes: %q", content)
	}
}

func TestWorktreeApplyUnstartedConservativeProof(t *testing.T) {
	ctx := context.Background()
	source, review, commit := reviewedApplyFixture(t)
	probe := func(want bool) {
		t.Helper()
		got, err := WorktreeApplyUnstarted(ctx, source, review.Branch, review.BaseCommit, commit)
		if err != nil || got != want {
			t.Fatalf("unstarted = %t, want %t: %v", got, want, err)
		}
	}
	probe(true)
	stage, index, err := worktreeApplyPaths(ctx, source, review.Branch, review.BaseCommit, commit)
	must(t, err)
	must(t, os.WriteFile(index+".lock", []byte("unrelated Git lock"), 0600))
	probe(false)
	must(t, os.Remove(index+".lock"))
	writeWorktreeFile(t, source, "edited.txt", "untracked user data\n")
	probe(false)
	must(t, os.Remove(filepath.Join(source, "edited.txt")))
	reviewGit(t, source, "switch", "-c", "other")
	probe(false)
	reviewGit(t, source, "switch", "source")
	lease, err := lockWorktreeIndex(source, stage, index)
	must(t, err)
	must(t, lease.close(true))
	probe(false)
	must(t, ApplyWorktreeCommit(ctx, source, review.Branch, review.BaseCommit, commit))
	probe(false)
}

func TestWorktreeApplyPreservesPendingGitOperationWithCleanStatus(t *testing.T) {
	ctx := context.Background()
	source, review, commit := reviewedApplyFixture(t)
	empty := reviewGit(t, source, "commit-tree", review.BaseCommit+"^{tree}", "-p", review.BaseCommit, "-m", "empty user commit")
	if out, err := exec.Command("git", "-C", source, "cherry-pick", empty).CombinedOutput(); err == nil {
		t.Fatalf("empty cherry-pick unexpectedly completed: %s", out)
	}
	if status := reviewGit(t, source, "status", "--porcelain"); status != "" {
		t.Fatalf("cherry-pick fixture status is dirty: %q", status)
	}
	if err := ApplyWorktreeCommit(ctx, source, review.Branch, review.BaseCommit, commit); !errors.Is(err, ErrWorktreeDirty) || !errors.Is(err, ErrWorktreeUnapplied) {
		t.Fatalf("applied during a pending Git operation: %v", err)
	}
	assertWorktreeRef(t, source, review.Branch, review.BaseCommit)
	assertWorktreeRef(t, source, "CHERRY_PICK_HEAD", empty)
	if _, err := os.Stat(filepath.Join(source, "reviewed.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pending Git operation still modified the source files: %v", err)
	}
}

func reviewedApplyFixture(t *testing.T) (string, WorktreePreview, string) {
	t.Helper()
	ctx := context.Background()
	source, private := reviewRepository(t)
	attempt, err := CreateWorktree(ctx, source, private, "attempt", "")
	must(t, err)
	writeWorktreeFile(t, attempt.Path, "reviewed.txt", "approved\n")
	review, err := PreviewWorktree(ctx, source, private, "attempt", attempt)
	must(t, err)
	commit, err := PrepareWorktreeCommit(ctx, source, private, "attempt", attempt, reviewApplication(review.Branch, review.BaseCommit, review.Tree))
	must(t, err)
	return source, review, commit
}

func assertWorktreeRef(t *testing.T, source, ref, expected string) {
	t.Helper()
	if got := reviewGit(t, source, "rev-parse", "--verify", ref); got != expected {
		t.Fatalf("%s = %q, expected %q", ref, got, expected)
	}
}
