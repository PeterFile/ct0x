package workspacefs

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
)

func TestWorktreeSyncProtectsOriginals(t *testing.T) {
	for _, mode := range []string{"clean", "included", "conflict", "dirty", "moved", "interrupted", "dirty-after-registration"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			source, parent := threeWayRepository(t, "sha1")
			writeWorktreeFile(t, source, "draft", "base\n")
			reviewGit(t, source, "add", ".")
			reviewGit(t, source, "commit", "-m", "base")
			old, err := CreateWorktree(ctx, source, parent, "old", "")
			must(t, err)
			writeWorktreeFile(t, old.Path, "draft", "reviewed\n")
			writeWorktreeFile(t, source, "upstream", "new\n")
			if mode == "conflict" {
				writeWorktreeFile(t, source, "draft", "conflict\n")
			} else if mode == "included" {
				writeWorktreeFile(t, source, "draft", "reviewed\n")
			}
			reviewGit(t, source, "add", ".")
			reviewGit(t, source, "commit", "-m", "upstream")
			if mode == "dirty" {
				writeWorktreeFile(t, source, "upstream", "local\n")
			}
			index := filepath.Join(source, ".git", "index")
			before, err := os.ReadFile(index)
			must(t, err)
			head := reviewGit(t, source, "rev-parse", "HEAD")
			next := domain.Worktree{Path: filepath.Join(parent, "next"), BaseCommit: head, State: domain.WorktreeActive}
			var bound string
			_, err = VisitWorktreeDiff(ctx, source, parent, "old", old, func(p WorktreePreview, diff WorktreeDiff) error {
				return diff.VisitThreeWay(ctx, source, p.Branch, func(m WorktreeThreeWay, files WorktreeMergeDiff) error {
					if mode == "moved" {
						reviewGit(t, source, "commit", "--allow-empty", "-m", "drift")
						head = reviewGit(t, source, "rev-parse", "HEAD")
						before, err = os.ReadFile(index)
						must(t, err)
					}
					initial, err := files.Sync(parent, "next", next, "", func(key string) error {
						bound = key
						if mode == "dirty-after-registration" {
							writeWorktreeFile(t, source, "upstream", "local\n")
						}
						if mode == "interrupted" {
							return domain.Conflict
						}
						return nil
					})
					switch mode {
					case "conflict", "moved", "dirty":
						want := ErrWorktreeReviewChanged
						if mode == "dirty" {
							want = ErrWorktreeDirty
						}
						if !errors.Is(err, want) || bound != "" {
							t.Fatalf("unsafe sync: %v, %q", err, bound)
						}
						if _, err := os.Lstat(next.Path); !errors.Is(err, os.ErrNotExist) {
							t.Fatalf("unexpected candidate: %v", err)
						}
					case "interrupted", "dirty-after-registration":
						var want error = domain.Conflict
						if mode == "dirty-after-registration" {
							want = ErrWorktreeDirty
						}
						if !errors.Is(err, want) || bound == "" {
							t.Fatalf("registration returned %v, %q, want %v with a bound root", err, bound, want)
						}
						if _, err := files.Sync(parent, "next", next, bound, nil); err == nil {
							t.Fatal("unverified candidate was promoted")
						}
						inventory, err := InspectWorktreeDiscard(ctx, source, parent, "next", next)
						must(t, err)
						must(t, PrepareWorktreeDiscard(ctx, source, parent, "next", next, inventory.Target))
						must(t, FinishWorktreeDiscard(ctx, source, parent, "next", next, inventory.Target))
					default:
						must(t, err)
						if bound == "" || initial.Tree != m.Tree || initial.BaseCommit != m.Target || initial.Branch != p.Branch || initial.Changed != (mode == "clean") {
							t.Fatalf("invalid candidate %+v", initial)
						}
						if mode == "clean" {
							if _, err := git(ctx, source, "cat-file", "-e", m.Tree); err == nil {
								t.Fatal("merged objects leaked into source")
							}
							if _, err := files.Sync(parent, "next", next, "replacement", nil); !errors.Is(err, ErrRootChanged) {
								t.Fatalf("replaced root accepted: %v", err)
							}
							if _, err := files.Sync(parent, "next", next, "", nil); !errors.Is(err, ErrRootChanged) {
								t.Fatalf("accepted existing tree without a binding: %v", err)
							}
							again, err := files.Sync(parent, "next", next, bound, nil)
							must(t, err)
							if again != initial {
								t.Fatalf("changed on retry %+v", again)
							}
							writeWorktreeFile(t, next.Path, "draft", "later\n")
							if _, err := files.Sync(parent, "next", next, bound, nil); !errors.Is(err, ErrWorktreeReviewChanged) {
								t.Fatalf("reused changed candidate: %v", err)
							}
						} else {
							must(t, ReleaseWorktree(ctx, source, parent, "next", next))
						}
					}
					return nil
				})
			})
			must(t, err)
			data, err := os.ReadFile(filepath.Join(old.Path, "draft"))
			must(t, err)
			after, err := os.ReadFile(index)
			must(t, err)
			dirty := reviewGit(t, source, "status", "--porcelain") != ""
			if string(data) != "reviewed\n" || !bytes.Equal(before, after) || reviewGit(t, source, "rev-parse", "HEAD") != head ||
				dirty != (mode == "dirty" || mode == "dirty-after-registration") {
				t.Fatal("source or original worktree changed")
			}
		})
	}
}

func TestWorktreeSyncInputPathsStream(t *testing.T) {
	list := syncFileList{roots: []string{"previous", "target"}, paths: syncInputPaths{}}
	for _, chunk := range [][]byte{[]byte("dir/sp"), []byte("lit\x00"), bytes.Repeat([]byte("repeated-path\x00"), 80000)} {
		if n, err := list.Write(chunk); err != nil || n != len(chunk) {
			t.Fatalf("cannot collect all paths: %d %v", n, err)
		}
	}
	for _, root := range list.roots {
		for _, name := range []string{".", "dir", "dir/split", "repeated-path"} {
			if _, ok := list.paths[root][name]; !ok {
				t.Fatalf("missing path %s/%s", root, name)
			}
		}
	}
	if _, err := list.Write([]byte("../foreign\x00")); !errors.Is(err, ErrPath) {
		t.Fatalf("allowed foreign path: %v", err)
	}
}
