//go:build unix

package workspacefs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestWorktreeThreeWayUsesCommittedTipsAndProtectsIgnoredFiles(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			source, private := threeWayRepository(t, format)
			reviewGit(t, source, "commit", "--allow-empty", "-m", "base")
			ctx := context.Background()
			attempt, err := CreateWorktree(ctx, source, private, "threeway", "")
			must(t, err)
			writeWorktreeFile(t, attempt.Path, "reviewed.txt", "reviewed file\n")
			writeWorktreeFile(t, source, ".gitignore", "reviewed.txt\ncache.txt\n")
			writeWorktreeFile(t, source, "upstream.txt", "committed upstream file\n")
			reviewGit(t, source, "add", ".")
			reviewGit(t, source, "commit", "-m", "new upstream commit")
			head := reviewGit(t, source, "rev-parse", "HEAD")
			reviewGit(t, source, "update-index", "--split-index")
			sharedIndex := reviewGit(t, source, "rev-parse", "--shared-index-path")
			if !filepath.IsAbs(sharedIndex) {
				sharedIndex = filepath.Join(source, sharedIndex)
			}
			old := time.Unix(1, 0)
			must(t, os.Chtimes(sharedIndex, old, old))
			writeWorktreeFile(t, source, "local.txt", "unrelated untracked file\n")
			writeWorktreeFile(t, source, "cache.txt", "unrelated ignored file\n")
			writeWorktreeFile(t, source, "reviewed.txt", "colliding ignored file\n")
			indexPath := reviewGit(t, source, "rev-parse", "--path-format=absolute", "--git-path", "index")
			before, err := os.ReadFile(indexPath)
			must(t, err)
			repository, err := WorktreeMergeRepository(ctx, source)
			must(t, err)
			var resultTree string
			visit := func(review func(WorktreeThreeWay, WorktreeMergeDiff) error) {
				t.Helper()
				_, err := VisitWorktreeDiff(ctx, source, private, "threeway", attempt,
					func(p WorktreePreview, diff WorktreeDiff) error {
						return diff.VisitThreeWay(ctx, source, p.Branch, review)
					})
				must(t, err)
			}
			visit(func(r WorktreeThreeWay, diff WorktreeMergeDiff) error {
				if r.Repository != repository || r.Target != head || !r.Dirty || r.Unchanged || len(r.Conflicts) != 0 {
					t.Fatalf("unexpected ignored collision plan: %+v", r)
				}
				if err := diff.Promote(); !errors.Is(err, ErrWorktreeDirty) {
					t.Fatalf("ignored collision permitted object publication: %v", err)
				}
				resultTree = r.Tree
				return nil
			})
			must(t, os.Remove(filepath.Join(source, "reviewed.txt")))
			if _, err := git(ctx, source, "cat-file", "-e", resultTree); err == nil {
				t.Fatal("preview wrote the merged tree into the source object directory")
			}
			visit(func(r WorktreeThreeWay, diff WorktreeMergeDiff) error {
				if r.Repository != repository || r.Target != head || r.Dirty || r.Tree != resultTree || r.Unchanged {
					t.Fatalf("unrelated user files blocked the clean plan: %+v", r)
				}
				return diff.Promote()
			})
			for path, want := range map[string]string{"upstream.txt": "committed upstream file", "reviewed.txt": "reviewed file"} {
				if got := reviewGit(t, source, "show", resultTree+":"+path); got != want {
					t.Fatalf("promoted %s = %q, want %q", path, got, want)
				}
			}
			after, err := os.ReadFile(indexPath)
			must(t, err)
			if !bytes.Equal(before, after) || reviewGit(t, source, "rev-parse", "HEAD") != head {
				t.Fatal("planning or object publication changed the source index or HEAD")
			}
			info, err := os.Stat(sharedIndex)
			must(t, err)
			if !info.ModTime().Equal(old) {
				t.Fatal("planning refreshed the source split index metadata")
			}
			for path, want := range map[string]string{"local.txt": "unrelated untracked file\n", "cache.txt": "unrelated ignored file\n"} {
				got, err := os.ReadFile(filepath.Join(source, path))
				must(t, err)
				if string(got) != want {
					t.Fatalf("preserved source %s = %q, want %q", path, got, want)
				}
			}
		})
	}
}

func TestWorktreeThreeWayConflictNeverRunsConfiguredMergeDriver(t *testing.T) {
	source, private := threeWayRepository(t, "sha1")
	name := "(:禁用)[?].txt"
	sentinel := filepath.Join(t.TempDir(), "driver-ran")
	reviewGit(t, source, "config", "merge.fixture.driver", fmt.Sprintf("touch %q", sentinel))
	writeWorktreeFile(t, source, ".gitattributes", "* merge=fixture\n")
	writeWorktreeFile(t, source, name, "base text\n")
	reviewGit(t, source, "add", ".")
	reviewGit(t, source, "commit", "-m", "base")
	ctx := context.Background()
	attempt, err := CreateWorktree(ctx, source, private, "threeway", "")
	must(t, err)
	writeWorktreeFile(t, attempt.Path, name, "reviewed text\n")
	writeWorktreeFile(t, source, name, "upstream text\n")
	reviewGit(t, source, "add", ".")
	reviewGit(t, source, "commit", "-m", "upstream")
	writeWorktreeFile(t, source, name, "uncommitted user text\n")
	var first WorktreeThreeWay
	var firstPatch string
	for i := 0; i < 2; i++ {
		_, err = VisitWorktreeDiff(ctx, source, private, "threeway", attempt, func(p WorktreePreview, diff WorktreeDiff) error {
			return diff.VisitThreeWay(ctx, source, p.Branch, func(r WorktreeThreeWay, view WorktreeMergeDiff) error {
				if !r.Dirty || len(r.Conflicts) != 1 || r.Conflicts[0].Path != name || r.Conflicts[0].Type != "content" {
					t.Fatalf("source working copy obscured the committed conflict: %+v", r)
				}
				patch, err := view.File(r.Conflicts[0].Key, 0, "")
				must(t, err)
				if !strings.Contains(patch.Patch, "+<<<<<<<") || !strings.Contains(patch.Patch, "+reviewed text") ||
					strings.Contains(patch.Patch, "uncommitted user text") {
					t.Fatalf("incorrect conflict hunk: %q", patch.Patch)
				}
				if i == 0 {
					first, firstPatch = r, patch.Patch
				} else if first.Tree != r.Tree || first.Conflicts[0] != r.Conflicts[0] || firstPatch != patch.Patch {
					t.Fatal("replaying the same inputs changed the conflict preview")
				}
				if err := view.Promote(); !errors.Is(err, ErrWorktreeReviewChanged) {
					t.Fatalf("conflicted tree was eligible for promotion: %v", err)
				}
				if _, err := view.File(strings.Repeat("0", 64), 0, ""); !errors.Is(err, domain.NotFound) {
					t.Fatalf("unlisted conflict key was accepted: %v", err)
				}
				return nil
			})
		})
		must(t, err)
	}
	if _, err := os.Stat(sentinel); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("external merge driver ran: %v", err)
	}
	if _, err := git(ctx, source, "cat-file", "-e", first.Tree); err == nil {
		t.Fatal("preview published a conflicted tree")
	}
	content, err := os.ReadFile(filepath.Join(source, name))
	must(t, err)
	if string(content) != "uncommitted user text\n" {
		t.Fatalf("preview changed user file: %q", content)
	}
}

func threeWayRepository(t *testing.T, format string) (string, string) {
	t.Helper()
	source, private := worktreeTempDir(t), worktreeTempDir(t)
	must(t, os.Chmod(private, 0700))
	reviewGit(t, source, "init", "--initial-branch=source", "--object-format="+format)
	reviewGit(t, source, "config", "user.email", "fixture@example.invalid")
	reviewGit(t, source, "config", "user.name", "Fixture")
	return source, private
}
