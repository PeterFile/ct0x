//go:build unix

package workspacefs

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPinnedVerificationTreeClose(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	parent := filepath.Join(root, "staging")
	must(t, os.Mkdir(parent, 0700))
	tree, stage, err := makePinnedVerificationTree(parent)
	must(t, err)
	outside := filepath.Join(root, "outside")
	must(t, os.Mkdir(outside, 0700))
	sentinel := filepath.Join(outside, "kept")
	must(t, os.WriteFile(sentinel, []byte("outside"), 0600))
	must(t, os.WriteFile(filepath.Join(tree.Path, "materialized"), []byte("verified snapshot"), 0600))
	must(t, os.Symlink(outside, filepath.Join(tree.Path, "link")))
	must(t, tree.Close())
	if _, err := os.Lstat(stage); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stage survives successful cleanup: %v", err)
	}
	must(t, tree.Close())
	must(t, os.Remove(parent))
	must(t, tree.Close())
	if data, err := os.ReadFile(sentinel); err != nil || string(data) != "outside" {
		t.Fatalf("external file linked from the tree changed: %q, %v", data, err)
	}
}

func TestPinnedVerificationTreeCloseRejectsReplacedStage(t *testing.T) {
	for _, symlink := range []bool{false, true} {
		label := "directory"
		if symlink {
			label = "symlink"
		}
		t.Run(label, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			must(t, err)
			parent := filepath.Join(root, "staging")
			must(t, os.Mkdir(parent, 0700))
			tree, stage, err := makePinnedVerificationTree(parent)
			must(t, err)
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
			if err := tree.Close(); !errors.Is(err, ErrRootChanged) {
				t.Fatalf("cleanup after stage replacement: %v", err)
			}
			if data, err := os.ReadFile(sentinel); err != nil || string(data) != "replacement" {
				t.Fatalf("replacement affected by cleanup: %q, %v", data, err)
			}
			must(t, os.Rename(stage, filepath.Join(parent, "other")))
			must(t, os.Rename(original, stage))
			must(t, tree.Close())
			if data, err := os.ReadFile(filepath.Join(parent, "other", "tree", "kept")); err != nil || string(data) != "replacement" {
				t.Fatalf("replacement affected by retry: %q, %v", data, err)
			}
		})
	}
}
