package workspacefs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestDarwinSealWorktreeVolumeVerification(t *testing.T) {
	if os.Getenv("AW_TEST_DARWIN_VOLUME") != "1" {
		t.Skip("set AW_TEST_DARWIN_VOLUME=1 to test a synthetic APFS image")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	root, err := os.MkdirTemp("", "aw-pinned-volume-")
	must(t, err)
	root, err = filepath.EvalSymlinks(root)
	must(t, err)
	volumes, source := filepath.Join(root, "volumes"), filepath.Join(root, "source")
	store, materializations := filepath.Join(root, "packs"), filepath.Join(root, "materializations")
	for _, dir := range []string{volumes, source, store, materializations} {
		must(t, os.Mkdir(dir, 0700))
	}
	binding := PinnedVerificationBinding{Scope: domain.Scope{ProjectID: "project", ChannelID: "channel", ThreadID: "thread"},
		TaskID: "task", AttemptID: "attempt"}
	var volume WorktreeVolume
	detached := false
	t.Cleanup(func() {
		if volume.Generation != "" && !detached {
			cleanup, cancel := context.WithTimeout(context.Background(), 35*time.Second)
			defer cancel()
			if _, err := SealWorktreeVolume(cleanup, volumes, binding.AttemptID, volume.Generation); err != nil {
				t.Errorf("APFS fixture kept at %s: %v", root, err)
				return
			}
			if _, err := UnmountWorktreeVolumeReview(cleanup, volumes, binding.AttemptID, volume.Generation); err != nil {
				t.Errorf("APFS fixture kept at %s: %v", root, err)
				return
			}
		}
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	call := func(args ...string) string {
		t.Helper()
		out, err := worktreeGitResult(volumeGit(ctx, source, root, args...))
		must(t, err)
		return strings.TrimSpace(out)
	}
	call("init", "-q")
	must(t, os.WriteFile(filepath.Join(source, "result.txt"), []byte("base\n"), 0600))
	call("add", "result.txt")
	call("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "base")
	base := call("rev-parse", "HEAD")
	volume, err = CreateWorktreeVolume(ctx, volumes, binding.AttemptID, 256<<20)
	must(t, err)
	checkout, err := MaterializeWorktreeVolume(ctx, volumes, binding.AttemptID, volume.Generation, source, base)
	must(t, err)
	must(t, os.WriteFile(filepath.Join(checkout.WorktreePath, "result.txt"), []byte("approved\n"), 0600))
	sealed, err := SealWorktreeVolume(ctx, volumes, binding.AttemptID, volume.Generation)
	must(t, err)
	snapshot, err := InspectWorktreeVolumeSnapshot(ctx, volumes, binding.AttemptID, volume.Generation)
	must(t, err)
	expected := domain.WorktreeVolumeRecord{WorktreeVolumeExecution: domain.WorktreeVolumeExecution{
		Generation: volume.Generation, VolumeUUID: volume.VolumeUUID, RootIdentity: checkout.RootIdentity,
		WritableRoot: checkout.WorktreePath, ReviewRoot: snapshot.WorktreePath,
	}, Source: source, BaseCommit: base, Fence: string(sealed.Fence), Snapshot: snapshot.SnapshotIdentity, Tree: snapshot.Tree, HasChanges: true}
	wrong := expected
	wrong.Tree = strings.Repeat("f", len(expected.Tree))
	if _, err := SealWorktreeVolumeVerification(ctx, volumes, store, binding, wrong); !errors.Is(err, ErrWorktreeVolumeChanged) {
		t.Fatalf("pack accepted a mismatching approved tree: %v", err)
	}
	entries, err := os.ReadDir(store)
	must(t, err)
	if len(entries) != 0 {
		t.Fatalf("pack store changed on snapshot mismatch: %v", entries)
	}
	must(t, os.Rename(source, source+"-moved"))
	ref, err := SealWorktreeVolumeVerification(ctx, volumes, store, binding, expected)
	must(t, err)
	if ref.Tree != expected.Tree {
		t.Fatalf("packed tree %s, want %s", ref.Tree, expected.Tree)
	}
	_, err = UnmountWorktreeVolumeReview(ctx, volumes, binding.AttemptID, volume.Generation)
	must(t, err)
	detached = true
	verified, err := MaterializePinnedVerification(ctx, store, materializations, ref, binding)
	must(t, err)
	defer verified.Close()
	if data, err := os.ReadFile(filepath.Join(verified.Path, "result.txt")); err != nil || string(data) != "approved\n" {
		t.Fatalf("detached verification tree content: %q, %v", data, err)
	}
}
