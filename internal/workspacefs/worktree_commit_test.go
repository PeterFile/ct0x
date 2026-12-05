//go:build unix

package workspacefs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorktreeCurrentBlockDoesNotInvokeConfiguredFilter(t *testing.T) {
	ctx := context.Background()
	source, private := reviewRepository(t)
	writeWorktreeFile(t, source, ".gitattributes", "file.txt filter=fixture\n")
	writeWorktreeFile(t, source, "file.txt", "before\n")
	reviewGit(t, source, "add", ".")
	reviewGit(t, source, "commit", "-m", "fixture")
	branch := reviewGit(t, source, "symbolic-ref", "HEAD")
	base := reviewGit(t, source, "rev-parse", "HEAD")
	marker := filepath.Join(private, "filter-ran")
	reviewGit(t, source, "config", "filter.fixture.clean", "touch '"+marker+"'; cat")
	writeWorktreeFile(t, source, "file.txt", "after\n")

	reason, err := WorktreeCurrentBlock(ctx, source, branch, base)
	must(t, err)
	if !strings.Contains(reason, "外部 Git 文件过滤器") {
		t.Fatalf("current checkout did not explain the filter boundary: %q", reason)
	}
	if _, err := os.Lstat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("status evaluation ran the configured filter: %v", err)
	}
}

func TestCreateReviewedBranchReportsUnappliedBeforeRefCommit(t *testing.T) {
	ctx := context.Background()
	source, _ := reviewRepository(t)
	base := reviewGit(t, source, "rev-parse", "HEAD")
	reviewGit(t, source, "branch", "reviewed/child")

	err := CreateReviewedWorktreeBranch(ctx, source, "refs/heads/reviewed", base, nil)
	if !errors.Is(err, ErrWorktreeUnapplied) || errors.Is(err, ErrWorktreeReconcile) {
		t.Fatalf("namespace collision should report an unapplied operation: %v", err)
	}
	if reviewGit(t, source, "rev-parse", "refs/heads/reviewed/child") != base {
		t.Fatal("existing descendant ref was changed")
	}
	must(t, CreateReviewedWorktreeBranch(ctx, source, "refs/heads/reviewed/sibling", base, nil))
	if reviewGit(t, source, "rev-parse", "refs/heads/reviewed/sibling") != base || reviewGit(t, source, "symbolic-ref", "HEAD") != "refs/heads/source" {
		t.Fatal("created branch did not preserve the checkout")
	}
}
