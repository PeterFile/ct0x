//go:build unix

package workspacefs

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestCleanupPinnedVerificationTree(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	parent := filepath.Join(root, "retained")
	must(t, os.Mkdir(parent, 0700))
	tree, stage, err := makePinnedVerificationTree(parent)
	must(t, err)
	must(t, tree.Retain())
	outside := filepath.Join(root, "outside")
	must(t, os.Mkdir(outside, 0700))
	sentinel := filepath.Join(outside, "kept")
	must(t, os.WriteFile(sentinel, []byte("outside"), 0600))
	must(t, os.WriteFile(filepath.Join(tree.Path, "materialized"), []byte("verified snapshot"), 0600))
	must(t, os.Symlink(outside, filepath.Join(tree.Path, "link")))
	if err := CleanupPinnedVerificationTree(parent, tree.Path, "workspace:0:0"); !errors.Is(err, ErrRootChanged) {
		t.Fatalf("cleanup with a wrong resource key: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(tree.Path, "materialized")); err != nil || string(data) != "verified snapshot" {
		t.Fatalf("wrong key affected the tree: %q, %v", data, err)
	}
	must(t, CleanupPinnedVerificationTree(parent, tree.Path, tree.ResourceKey))
	if _, err := os.Lstat(stage); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stage survives successful cleanup: %v", err)
	}
	must(t, CleanupPinnedVerificationTree(parent, tree.Path, tree.ResourceKey))
	must(t, os.Remove(parent))
	must(t, CleanupPinnedVerificationTree(parent, tree.Path, tree.ResourceKey))
	if data, err := os.ReadFile(sentinel); err != nil || string(data) != "outside" {
		t.Fatalf("external file linked from the tree changed: %q, %v", data, err)
	}
}

func TestCleanupPinnedVerificationTreeRejectsReplacedStage(t *testing.T) {
	for _, symlink := range []bool{false, true} {
		label := "directory"
		if symlink {
			label = "symlink"
		}
		t.Run(label, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			must(t, err)
			parent := filepath.Join(root, "retained")
			must(t, os.Mkdir(parent, 0700))
			tree, stage, err := makePinnedVerificationTree(parent)
			must(t, err)
			must(t, tree.Retain())
			original := filepath.Join(parent, "moved")
			must(t, os.Rename(stage, original))
			replacement := stage
			if symlink {
				replacement = filepath.Join(parent, "unrelated")
			}
			must(t, os.MkdirAll(filepath.Join(replacement, "tree"), 0700))
			sentinel := filepath.Join(replacement, "tree", "kept")
			must(t, os.WriteFile(sentinel, []byte("replacement"), 0600))
			if symlink {
				must(t, os.Symlink(replacement, stage))
			}
			if err := CleanupPinnedVerificationTree(parent, tree.Path, tree.ResourceKey); !errors.Is(err, ErrRootChanged) {
				t.Fatalf("cleanup after stage replacement: %v", err)
			}
			if data, err := os.ReadFile(sentinel); err != nil || string(data) != "replacement" {
				t.Fatalf("replacement affected by cleanup: %q, %v", data, err)
			}
			if err := CleanupPinnedVerificationTree(parent, filepath.Join(original, "tree"), tree.ResourceKey); !errors.Is(err, ErrPinnedVerificationInvalid) {
				t.Fatalf("cleanup outside private stage naming: %v", err)
			}
		})
	}
}
