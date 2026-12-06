package workspacefs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"agentworkspace/internal/domain"
)

const (
	worktreeVolumeDiscarding WorktreeVolumePhase = "discarding"
	worktreeVolumeDiscarded  WorktreeVolumePhase = "discarded"
)

func InspectWorktreeVolumeDiscard(ctx context.Context, parent string, attemptID domain.ID, record domain.WorktreeVolumeRecord) (WorktreeDiscardInventory, error) {
	empty := WorktreeDiscardInventory{}
	control, err := openVolumeControl(parent, attemptID, false, darwinWorktreeVolumeDriver{run: runWorktreeVolumeTool})
	if err != nil {
		return empty, err
	}
	defer control.lock.Close()
	identity, err := control.discardIdentity(record)
	if err != nil {
		return empty, err
	}
	return control.inspectDiscard(ctx, record, identity)
}

func DiscardWorktreeVolume(ctx context.Context, parent string, attemptID domain.ID, record domain.WorktreeVolumeRecord, expected WorktreeDiscardTarget) error {
	return discardWorktreeVolume(ctx, parent, attemptID, record, expected, darwinWorktreeVolumeDriver{run: runWorktreeVolumeTool})
}

func discardWorktreeVolume(ctx context.Context, parent string, attemptID domain.ID, record domain.WorktreeVolumeRecord, expected WorktreeDiscardTarget, driver worktreeVolumeDriver) error {
	if !validVolumeDiscardTarget(expected) {
		return ErrWorktreeVolumeChanged
	}
	control, err := openVolumeControl(parent, attemptID, false, driver)
	if err != nil {
		return err
	}
	defer control.lock.Close()
	identity, err := control.discardIdentity(record)
	if err != nil || identity != expected.Identity {
		return errors.Join(ErrWorktreeVolumeChanged, err)
	}
	switch control.state.Phase {
	case worktreeVolumeDiscarding, worktreeVolumeDiscarded:
		if control.state.Discard == nil || *control.state.Discard != expected {
			return ErrWorktreeVolumeChanged
		}
	case WorktreeVolumeReview:
		inventory, err := control.inspectDiscard(ctx, record, identity)
		if err != nil {
			return err
		}
		if inventory.Target != expected {
			return errors.Join(ErrWorktreeDiscardChanged, ErrWorktreeVolumeChanged)
		}
		control.state.Discard = &expected
		if err := control.setPhase(worktreeVolumeDiscarding); err != nil {
			return err
		}
	default:
		return ErrWorktreeVolumeChanged
	}
	return control.finishDiscard(ctx)
}

func (control *volumeControl) discardIdentity(record domain.WorktreeVolumeRecord) (string, error) {
	volume, checkout := control.receipt(), control.state.Checkout
	if checkout == nil || checkout.Root == (volumeBackingIdentity{}) || record.TurnID == "" ||
		record.Generation != volume.Generation || record.VolumeUUID == "" || record.VolumeUUID != volume.VolumeUUID ||
		record.Fence == "" || record.Fence != string(volume.Fence) ||
		record.Source != checkout.Source || record.BaseCommit != checkout.Base || !commitID.MatchString(record.Tree) ||
		record.WritableRoot != filepath.Join(volume.WritablePath, "checkout", "worktree") ||
		record.ReviewRoot != filepath.Join(volume.ReviewPath, "checkout", "worktree") ||
		!validVolumeDiscardDigest(record.RootIdentity) || !validVolumeDiscardDigest(record.Snapshot) {
		return "", ErrWorktreeVolumeChanged
	}
	binding := strings.Join([]string{string(volume.AttemptID), string(record.TurnID), volume.Generation, volume.VolumeUUID,
		record.RootIdentity, record.ResourceKey, record.BaseCommit, record.Source, record.Fence, record.Snapshot, record.Tree}, "\x00")
	return fmt.Sprintf("%x", sha256.Sum256([]byte(binding))), nil
}

func (control *volumeControl) inspectDiscard(ctx context.Context, record domain.WorktreeVolumeRecord, identity string) (WorktreeDiscardInventory, error) {
	var result WorktreeDiscardInventory
	_, err := control.withSnapshot(ctx, record.Generation, false,
		func(snapshot WorktreeVolumeSnapshot, _ func(...string) *exec.Cmd, _ string, _ volumeCheckoutJournal) error {
			if snapshot.RootIdentity != record.RootIdentity || snapshot.WorktreePath != record.ReviewRoot ||
				snapshot.SnapshotIdentity != record.Snapshot || snapshot.Tree != record.Tree ||
				(len(snapshot.Paths) != 0) != record.HasChanges {
				return ErrWorktreeVolumeChanged
			}
			contents, err := inspectWorktreeDiscardContents(ctx, snapshot.WorktreePath)
			if err != nil {
				return err
			}
			observed, _, err := control.observe(ctx)
			if err != nil || observed != snapshot.Volume {
				return errors.Join(ErrWorktreeVolumeChanged, err)
			}
			result = WorktreeDiscardInventory{
				Target: WorktreeDiscardTarget{Identity: identity, SHA256: contents.SHA256},
				Count:  contents.Count,
				Paths:  contents.Paths,
			}
			return nil
		})
	return result, err
}

func (control *volumeControl) finishDiscard(ctx context.Context) error {
	volume := control.receipt()
	backing, err := readVolumeBacking(volume.ImagePath)
	if errors.Is(err, os.ErrNotExist) {
		mount, _, err := control.driver.observe(ctx, volume)
		if err != nil || mount != WorktreeVolumeNotMounted {
			return errors.Join(ErrWorktreeVolumeUnknown, err)
		}
		if volume.Phase == worktreeVolumeDiscarded {
			return nil
		}
		return control.setPhase(worktreeVolumeDiscarded)
	}
	if err != nil || backing != control.state.Backing || volume.Phase != worktreeVolumeDiscarding {
		return errors.Join(ErrWorktreeVolumeChanged, err)
	}
	observed, _, err := control.observe(ctx)
	if err != nil {
		return err
	}
	switch observed.Mount {
	case WorktreeVolumeNotMounted:
	case WorktreeVolumeReadMount:
		if err := control.driver.detach(ctx, observed.ReviewPath); err != nil {
			_, err = control.afterDetachError(ctx, WorktreeVolumeReadMount, err)
			return err
		}
		observed, _, err = control.observe(ctx)
		if err != nil || observed.Mount != WorktreeVolumeNotMounted {
			return errors.Join(ErrWorktreeVolumeUnknown, err)
		}
	default:
		return ErrWorktreeVolumeChanged
	}
	if err := syncVolumeDirectory(control.dir); err != nil {
		return err
	}
	root, err := os.OpenRoot(control.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	lock, err := control.lock.Stat()
	if err != nil || !privateVolumeFile(lock) {
		return errors.Join(ErrWorktreeVolumeChanged, err)
	}
	actual, err := root.Lstat("lock")
	if err != nil || !os.SameFile(lock, actual) {
		return errors.Join(ErrWorktreeVolumeChanged, err)
	}
	backing, err = readVolumeBacking(volume.ImagePath)
	if err != nil || backing != control.state.Backing {
		return errors.Join(ErrWorktreeVolumeChanged, err)
	}
	if err := root.Remove(filepath.Base(volume.ImagePath)); err != nil {
		return errors.Join(ErrWorktreeVolumeUnknown, err)
	}
	return control.setPhase(worktreeVolumeDiscarded)
}

func validVolumeDiscardTarget(target WorktreeDiscardTarget) bool {
	return validVolumeDiscardDigest(target.Identity) && validVolumeDiscardDigest(target.SHA256)
}

func validVolumeDiscardDigest(value string) bool {
	if len(value) != sha256.Size*2 || strings.ToLower(value) != value {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}
