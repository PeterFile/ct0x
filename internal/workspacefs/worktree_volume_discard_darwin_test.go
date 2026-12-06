package workspacefs

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestWorktreeVolumeDiscardPreservesBusyAndReplacedImage(t *testing.T) {
	ctx := t.Context()
	parent, driver, volume, record, target := prepareVolumeDiscardForTest(t, true)
	wrong := target
	wrong.SHA256 = strings.Repeat("0", 64)
	if err := discardWorktreeVolume(ctx, parent, volume.AttemptID, record, wrong, driver); !errors.Is(err, ErrWorktreeVolumeChanged) ||
		errors.Is(err, ErrWorktreeDiscardChanged) {
		t.Fatalf("discard with a different confirmation after journaling: %v", err)
	}
	driver.detachErr = ErrWorktreeVolumeBusy
	if err := discardWorktreeVolume(ctx, parent, volume.AttemptID, record, target, driver); !errors.Is(err, ErrWorktreeVolumeBusy) {
		t.Fatalf("discard busy image: %v", err)
	}
	if driver.mount != WorktreeVolumeReadMount {
		t.Fatal("busy image lost its read-only mount")
	}
	if _, err := os.Stat(volume.ImagePath); err != nil {
		t.Fatalf("busy image was removed: %v", err)
	}
	driver.detachErr = nil
	driver.mount = WorktreeVolumeNotMounted
	original := volume.ImagePath + ".original"
	if err := os.Rename(volume.ImagePath, original); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(original, volume.ImagePath); err != nil {
		t.Fatal(err)
	}
	if err := discardWorktreeVolume(ctx, parent, volume.AttemptID, record, target, driver); !errors.Is(err, ErrWorktreeVolumeChanged) {
		t.Fatalf("discard a replaced image: %v", err)
	}
	if contents, err := os.ReadFile(original); err != nil || string(contents) != "owned synthetic image" {
		t.Fatalf("discard changed the symlink target: %q %v", contents, err)
	}
	if info, err := os.Lstat(volume.ImagePath); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("discard modified the replacement: %v", err)
	}
}

func TestWorktreeVolumeDiscardResumesOnlyRecordedUnlink(t *testing.T) {
	for _, confirmed := range []bool{false, true} {
		name := "unconfirmed"
		if confirmed {
			name = "confirmed"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			parent, driver, volume, record, target := prepareVolumeDiscardForTest(t, confirmed)
			other := filepath.Join(filepath.Dir(volume.ImagePath), "image-other.sparseimage")
			if err := os.WriteFile(other, []byte("other generation"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(volume.ImagePath); err != nil {
				t.Fatal(err)
			}
			if err := discardWorktreeVolume(ctx, parent, volume.AttemptID, record, target, driver); !errors.Is(err, ErrWorktreeVolumeUnknown) {
				t.Fatalf("a missing image with an attachment is unresolved: %v", err)
			}
			driver.mount = WorktreeVolumeNotMounted
			err := discardWorktreeVolume(ctx, parent, volume.AttemptID, record, target, driver)
			if !confirmed {
				if !errors.Is(err, ErrWorktreeVolumeUnknown) {
					t.Fatalf("a missing unconfirmed image is unresolved: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("resume after unlink: %v", err)
			}
			if err := discardWorktreeVolume(ctx, parent, volume.AttemptID, record, target, driver); err != nil {
				t.Fatalf("repeat discarded image: %v", err)
			}
			if _, err := sealWorktreeVolume(ctx, parent, volume.AttemptID, volume.Generation, driver); err == nil {
				t.Fatal("a discarded generation was reopened")
			}
			if data, err := os.ReadFile(other); err != nil || string(data) != "other generation" {
				t.Fatalf("another generation was changed: %q %v", data, err)
			}
		})
	}
}

func prepareVolumeDiscardForTest(t *testing.T, confirmed bool) (string, *testVolumeDriver, WorktreeVolume, domain.WorktreeVolumeRecord, WorktreeDiscardTarget) {
	t.Helper()
	ctx := t.Context()
	parent := discardVolumeTestParent(t)
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Join(parent, "volume-discard")) })
	source, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	driver := &testVolumeDriver{mount: WorktreeVolumeNotMounted, uuid: testVolumeUUID}
	volume, err := createWorktreeVolume(ctx, parent, "discard", 256<<20, driver)
	if err != nil {
		t.Fatal(err)
	}
	volume, err = sealWorktreeVolume(ctx, parent, volume.AttemptID, volume.Generation, driver)
	if err != nil {
		t.Fatal(err)
	}
	control, err := openVolumeControl(parent, volume.AttemptID, false, driver)
	if err != nil {
		t.Fatal(err)
	}
	defer control.lock.Close()
	root, err := volumePathIdentity(source)
	if err != nil {
		t.Fatal(err)
	}
	base := strings.Repeat("a", 40)
	control.state.Checkout = &volumeCheckoutJournal{Source: source, SourceIdentity: root, Base: base, Root: root}
	record := domain.WorktreeVolumeRecord{
		WorktreeVolumeExecution: domain.WorktreeVolumeExecution{
			Generation:   volume.Generation,
			VolumeUUID:   volume.VolumeUUID,
			RootIdentity: strings.Repeat("b", 64),
			WritableRoot: filepath.Join(volume.WritablePath, "checkout", "worktree"),
			ReviewRoot:   filepath.Join(volume.ReviewPath, "checkout", "worktree"),
		},
		TurnID: "turn", Source: source, BaseCommit: base, Tree: strings.Repeat("c", 40),
		Fence: string(volume.Fence), Snapshot: strings.Repeat("d", 64),
	}
	identity, err := control.discardIdentity(record)
	if err != nil {
		t.Fatal(err)
	}
	target := WorktreeDiscardTarget{Identity: identity, SHA256: strings.Repeat("e", 64)}
	if confirmed {
		control.state.Phase, control.state.Discard = worktreeVolumeDiscarding, &target
	}
	if err := control.save(); err != nil {
		t.Fatal(err)
	}
	return parent, driver, volume, record, target
}

func TestDarwinWorktreeVolumeDiscardReal(t *testing.T) {
	if os.Getenv("AW_TEST_DARWIN_VOLUME") != "1" {
		t.Skip("set AW_TEST_DARWIN_VOLUME=1 to test a freshly created synthetic APFS image")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	parent := discardVolumeTestParent(t)
	source, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		args = append([]string{"-C", source, "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false",
			"-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid"}, args...)
		output, err := exec.CommandContext(ctx, "git", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, output, err)
		}
		return strings.TrimSpace(string(output))
	}
	git("init", "-q")
	if err := os.WriteFile(filepath.Join(source, "tracked.txt"), []byte("source"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, ".gitignore"), []byte("scratch.txt\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-qm", "fixture")
	base := git("rev-parse", "HEAD")
	volume, err := CreateWorktreeVolume(ctx, parent, "discard-real", 256<<20)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := os.Lstat(volume.ImagePath); errors.Is(err, os.ErrNotExist) {
			_ = os.RemoveAll(filepath.Join(parent, "volume-discard-real"))
			return
		}
		cleanup, stop := context.WithTimeout(context.Background(), 35*time.Second)
		defer stop()
		if _, err := SealWorktreeVolume(cleanup, parent, volume.AttemptID, volume.Generation); err != nil {
			t.Errorf("synthetic image preserved for recovery: %s: %v", parent, err)
			return
		}
		if _, err := UnmountWorktreeVolumeReview(cleanup, parent, volume.AttemptID, volume.Generation); err != nil {
			t.Errorf("synthetic image preserved for recovery: %s: %v", parent, err)
			return
		}
		_ = os.RemoveAll(filepath.Join(parent, "volume-discard-real"))
	})
	checkout, err := MaterializeWorktreeVolume(ctx, parent, volume.AttemptID, volume.Generation, source, base)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(checkout.WorktreePath, "tracked.txt"), []byte("draft"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(checkout.WorktreePath, "scratch.txt"), []byte("ignored draft"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(source, "tracked.txt"), filepath.Join(checkout.WorktreePath, "external-link")); err != nil {
		t.Fatal(err)
	}
	sealed, err := SealWorktreeVolume(ctx, parent, volume.AttemptID, volume.Generation)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := InspectWorktreeVolumeSnapshot(ctx, parent, volume.AttemptID, volume.Generation)
	if err != nil {
		t.Fatal(err)
	}
	record := domain.WorktreeVolumeRecord{
		WorktreeVolumeExecution: domain.WorktreeVolumeExecution{
			Generation: volume.Generation, VolumeUUID: volume.VolumeUUID,
			RootIdentity: snapshot.RootIdentity,
			WritableRoot: checkout.WorktreePath,
			ReviewRoot:   snapshot.WorktreePath,
		},
		TurnID: "turn", Source: source, BaseCommit: base,
		Fence: string(sealed.Fence), Tree: snapshot.Tree, Snapshot: snapshot.SnapshotIdentity, HasChanges: true,
	}
	inventory, err := InspectWorktreeVolumeDiscard(ctx, parent, volume.AttemptID, record)
	if err != nil || !slices.Contains(inventory.Paths, "scratch.txt") || !slices.Contains(inventory.Paths, "external-link") {
		t.Fatalf("discard inventory omits ignored or linked contents: %+v %v", inventory, err)
	}
	wrong := inventory.Target
	wrong.SHA256 = strings.Repeat("0", 64)
	if err := DiscardWorktreeVolume(ctx, parent, volume.AttemptID, record, wrong); !errors.Is(err, ErrWorktreeDiscardChanged) {
		t.Fatalf("discard a stale confirmation before journaling: %v", err)
	}
	if _, err := os.Lstat(volume.ImagePath); err != nil {
		t.Fatalf("stale confirmation removed the image: %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := DiscardWorktreeVolume(ctx, parent, volume.AttemptID, record, inventory.Target); err != nil {
			t.Fatalf("discard pass %d: %v", i, err)
		}
	}
	if _, err := os.Lstat(volume.ImagePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("discard did not remove the image: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(source, "tracked.txt")); err != nil || string(data) != "source" || git("rev-parse", "HEAD") != base {
		t.Fatalf("discard changed source contents or branch: %q %v", data, err)
	}
}

func discardVolumeTestParent(t *testing.T) string {
	t.Helper()
	parent, err := os.MkdirTemp("", "aw-volume-discard-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(parent) })
	canonical, err := filepath.EvalSymlinks(parent)
	if err != nil {
		t.Fatal(err)
	}
	return canonical
}
