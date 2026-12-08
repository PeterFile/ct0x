//go:build unix

package workspacefs

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/artifactfs"
	"agentworkspace/internal/domain"
)

func TestPinnedDirectorySnapshotRoundTripAndIsolation(t *testing.T) {
	ctx := context.Background()
	base, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	src := filepath.Join(base, "project")
	store := filepath.Join(base, "packs")
	matParent := filepath.Join(base, "trees")
	for _, d := range []string{src, filepath.Join(src, ".git"), filepath.Join(src, stagingDirName), filepath.Join(src, "pkg"), filepath.Join(src, "empty-dir"), store, matParent} {
		must(t, os.MkdirAll(d, 0700))
	}
	must(t, os.WriteFile(filepath.Join(src, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0600))
	must(t, os.WriteFile(filepath.Join(src, stagingDirName, "tmp"), []byte("internal\n"), 0600))
	must(t, os.WriteFile(filepath.Join(src, "README.md"), []byte("hello snapshot\n"), 0644))
	must(t, os.WriteFile(filepath.Join(src, "pkg", "run.sh"), []byte("#!/bin/sh\necho ok\n"), 0755))
	must(t, os.Symlink("../README.md", filepath.Join(src, "pkg", "link.md")))

	binding := PinnedVerificationBinding{
		Scope: domain.Scope{ProjectID: "p", ChannelID: "c", ThreadID: "t"},
		TaskID: "task", AttemptID: "attempt",
	}
	ref, err := SealPinnedDirectorySnapshot(ctx, src, store, binding)
	must(t, err)
	if len(ref.Tree) != 64 || len(ref.SHA256) != 64 || ref.Size <= 0 {
		t.Fatalf("unexpected ref: %+v", ref)
	}

	must(t, os.WriteFile(filepath.Join(src, "README.md"), []byte("tampered live file\n"), 0600))

	tree, err := MaterializePinnedVerification(ctx, store, matParent, ref, binding)
	must(t, err)
	defer func() { must(t, tree.Close()) }()

	got, err := os.ReadFile(filepath.Join(tree.Path, "README.md"))
	must(t, err)
	if string(got) != "hello snapshot\n" {
		t.Fatalf("tampered live bytes leaked into materialized tree: %q", got)
	}
	for _, hidden := range []string{".git", stagingDirName} {
		if _, err := os.Lstat(filepath.Join(tree.Path, hidden)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("internal dir %s leaked into materialized tree: %v", hidden, err)
		}
	}
	linkTarget, err := os.Readlink(filepath.Join(tree.Path, "pkg", "link.md"))
	must(t, err)
	if linkTarget != "../README.md" {
		t.Fatalf("symlink target = %q, want ../README.md", linkTarget)
	}
	shInfo, err := os.Stat(filepath.Join(tree.Path, "pkg", "run.sh"))
	must(t, err)
	if shInfo.Mode().Perm()&0100 == 0 || shInfo.Mode().Perm()&0222 != 0 {
		t.Fatalf("unexpected file mode %v", shInfo.Mode().Perm())
	}
	dirInfo, err := os.Stat(filepath.Join(tree.Path, "empty-dir"))
	must(t, err)
	if !dirInfo.IsDir() || dirInfo.Mode().Perm() != 0700 {
		t.Fatalf("empty dir not preserved cleanly: %v", dirInfo.Mode())
	}

	ref2, err := SealPinnedDirectorySnapshot(ctx, src, store, binding)
	must(t, err)
	if ref2.Tree == ref.Tree {
		t.Fatalf("tampered source produced identical tree hash %s", ref2.Tree)
	}
}

func TestPinnedDirectorySnapshotSecurityRejections(t *testing.T) {
	ctx := context.Background()
	base, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	credHome := filepath.Join(base, "codex-home")
	must(t, os.Mkdir(credHome, 0700))
	must(t, os.WriteFile(filepath.Join(credHome, "auth.json"), []byte("secret"), 0600))
	t.Setenv("CODEX_HOME", credHome)

	store := filepath.Join(base, "packs")
	matParent := filepath.Join(base, "trees")
	must(t, os.MkdirAll(store, 0700))
	must(t, os.MkdirAll(matParent, 0700))
	binding := PinnedVerificationBinding{
		Scope: domain.Scope{ProjectID: "p", ChannelID: "c", ThreadID: "t"},
		TaskID: "task", AttemptID: "attempt",
	}

	t.Run("escaping symlink", func(t *testing.T) {
		src := filepath.Join(base, "escape")
		must(t, os.MkdirAll(src, 0700))
		must(t, os.Symlink("../codex-home/auth.json", filepath.Join(src, "leak")))
		if _, err := SealPinnedDirectorySnapshot(ctx, src, store, binding); !errors.Is(err, ErrPinnedVerificationInvalid) {
			t.Fatalf("escaping symlink err = %v, want ErrPinnedVerificationInvalid", err)
		}
	})

	t.Run("host credential hardlink", func(t *testing.T) {
		src := filepath.Join(base, "hardlink")
		must(t, os.MkdirAll(src, 0700))
		must(t, os.Link(filepath.Join(credHome, "auth.json"), filepath.Join(src, "alias")))
		if _, err := SealPinnedDirectorySnapshot(ctx, src, store, binding); !errors.Is(err, ErrProtected) {
			t.Fatalf("hardlink credential err = %v, want ErrProtected", err)
		}
	})

	t.Run("corrupted tree digest rejected", func(t *testing.T) {
		src := filepath.Join(base, "clean")
		must(t, os.MkdirAll(src, 0700))
		must(t, os.WriteFile(filepath.Join(src, "a.txt"), []byte("ok"), 0600))
		ref, err := SealPinnedDirectorySnapshot(ctx, src, store, binding)
		must(t, err)

		root, err := openPinnedVerificationPrivateRoot(store)
		must(t, err)
		artStore, err := artifactfs.New(root, pinnedVerificationPackBytes)
		must(t, err)
		_ = root.Close()
		defer artStore.Close()

		f, err := artStore.Open(ref.SHA256)
		must(t, err)
		var m pinnedVerificationManifest
		must(t, json.NewDecoder(f).Decode(&m))
		_ = f.Close()
		m.Tree = strings.Repeat("0", 64)
		raw, err := json.Marshal(m)
		must(t, err)
		blob, err := artStore.Put(strings.NewReader(string(raw)))
		must(t, err)
		badRef := PinnedVerificationRef{SHA256: blob.Hash, Size: blob.Size, Tree: m.Tree}
		if _, err := MaterializePinnedVerification(ctx, store, matParent, badRef, binding); !errors.Is(err, ErrPinnedVerificationInvalid) {
			t.Fatalf("corrupted digest err = %v, want ErrPinnedVerificationInvalid", err)
		}
	})

	t.Run("zero git invocations needed", func(t *testing.T) {
		src := filepath.Join(base, "plain-no-git")
		must(t, os.MkdirAll(src, 0700))
		must(t, os.WriteFile(filepath.Join(src, "main.txt"), []byte("no git here"), 0600))
		ref, err := SealPinnedDirectorySnapshot(ctx, src, store, binding)
		must(t, err)
		tree, err := MaterializePinnedVerification(ctx, store, matParent, ref, binding)
		must(t, err)
		defer tree.Close()
		cmd := exec.Command("ls", tree.Path)
		if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "main.txt") {
			t.Fatalf("unexpected tree listing: %s %v", out, err)
		}
	})

	t.Run("multi-hop escaping symlink rejected in seal", func(t *testing.T) {
		src := filepath.Join(base, "multihop-seal")
		must(t, os.MkdirAll(filepath.Join(src, "d1", "d2"), 0700))
		must(t, os.Symlink("../..", filepath.Join(src, "d1", "d2", "up")))
		must(t, os.Symlink("up/../../../codex-home/auth.json", filepath.Join(src, "d1", "d2", "escape")))
		if _, err := SealPinnedDirectorySnapshot(ctx, src, store, binding); !errors.Is(err, ErrPinnedVerificationInvalid) {
			t.Fatalf("multi-hop escaping symlink err = %v, want ErrPinnedVerificationInvalid", err)
		}

		srcMissing := filepath.Join(base, "multihop-seal-missing")
		must(t, os.MkdirAll(filepath.Join(srcMissing, "d1", "d2"), 0700))
		must(t, os.Symlink("../..", filepath.Join(srcMissing, "d1", "d2", "up")))
		must(t, os.Symlink("up/../../../does-not-exist", filepath.Join(srcMissing, "d1", "d2", "escape_missing")))
		if _, err := SealPinnedDirectorySnapshot(ctx, srcMissing, store, binding); !errors.Is(err, ErrPinnedVerificationInvalid) {
			t.Fatalf("multi-hop missing outside symlink err = %v, want ErrPinnedVerificationInvalid", err)
		}
	})

	t.Run("multi-hop escaping symlink rejected in materialize", func(t *testing.T) {
		root, err := openPinnedVerificationPrivateRoot(store)
		must(t, err)
		artStore, err := artifactfs.New(root, pinnedVerificationPackBytes)
		must(t, err)
		_ = root.Close()
		defer artStore.Close()

		var packBuf bytes.Buffer
		tw := tar.NewWriter(&packBuf)
		zeroTime := time.Unix(0, 0).UTC()
		must(t, tw.WriteHeader(&tar.Header{Name: "d1", Typeflag: tar.TypeDir, Mode: 0755, ModTime: zeroTime}))
		must(t, tw.WriteHeader(&tar.Header{Name: "d1/d2", Typeflag: tar.TypeDir, Mode: 0755, ModTime: zeroTime}))
		must(t, tw.WriteHeader(&tar.Header{Name: "d1/d2/up", Typeflag: tar.TypeSymlink, Linkname: "../..", Mode: 0777, ModTime: zeroTime}))
		must(t, tw.WriteHeader(&tar.Header{Name: "d1/d2/escape", Typeflag: tar.TypeSymlink, Linkname: "up/../../../outside", Mode: 0777, ModTime: zeroTime}))
		must(t, tw.Close())

		packBlob, err := artStore.Put(bytes.NewReader(packBuf.Bytes()))
		must(t, err)
		treeHash, err := digestSnapshotEntries([]snapshotManifestEntry{
			{Path: "d1", Type: "dir", Mode: 0755},
			{Path: "d1/d2", Type: "dir", Mode: 0755},
			{Path: "d1/d2/up", Type: "symlink", Mode: uint32(os.ModeSymlink | 0777), Link: "../.."},
			{Path: "d1/d2/escape", Type: "symlink", Mode: uint32(os.ModeSymlink | 0777), Link: "up/../../../outside"},
		})
		must(t, err)
		manifest := pinnedVerificationManifest{
			Version:      pinnedVerificationSnapshotVer,
			Kind:         pinnedVerificationSnapshotKind,
			Binding:      binding,
			Tree:         treeHash,
			ObjectFormat: "sha256",
			PackSHA256:   packBlob.Hash,
			PackSize:     packBlob.Size,
		}
		raw, err := json.Marshal(manifest)
		must(t, err)
		manifestBlob, err := artStore.Put(bytes.NewReader(raw))
		must(t, err)
		craftedRef := PinnedVerificationRef{SHA256: manifestBlob.Hash, Size: manifestBlob.Size, Tree: treeHash}
		if _, err := MaterializePinnedVerification(ctx, store, matParent, craftedRef, binding); !errors.Is(err, ErrPinnedVerificationInvalid) {
			t.Fatalf("materialize multi-hop escaping symlink err = %v, want ErrPinnedVerificationInvalid", err)
		}
	})

	t.Run("symlink loop rejected", func(t *testing.T) {
		src := filepath.Join(base, "loop")
		must(t, os.MkdirAll(src, 0700))
		must(t, os.Symlink("b", filepath.Join(src, "a")))
		must(t, os.Symlink("a", filepath.Join(src, "b")))
		if _, err := SealPinnedDirectorySnapshot(ctx, src, store, binding); !errors.Is(err, ErrPinnedVerificationInvalid) {
			t.Fatalf("symlink loop err = %v, want ErrPinnedVerificationInvalid", err)
		}
	})
}
