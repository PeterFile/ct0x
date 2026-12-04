package workspacefs

import (
	"context"
	"os/exec"
	"path/filepath"

	"agentworkspace/internal/domain"
)

func SealWorktreeVolumeVerification(ctx context.Context, volumeParent, packStore string, binding PinnedVerificationBinding, expected domain.WorktreeVolumeRecord) (PinnedVerificationRef, error) {
	var ref PinnedVerificationRef
	if !validPinnedVerificationBinding(binding) || !nativeSHA256(expected.Snapshot) ||
		!commitID.MatchString(expected.BaseCommit) || !commitID.MatchString(expected.Tree) {
		return ref, ErrPinnedVerificationInvalid
	}
	if fence := WorktreeVolumeFence(expected.Fence); fence != WorktreeVolumeOrdinaryDetach && fence != WorktreeVolumeObservedDetached {
		return ref, ErrWorktreeVolumeChanged
	}
	ctx, cancel := context.WithTimeout(ctx, pinnedVerificationTimeout)
	defer cancel()
	_, err := withWorktreeVolumeSnapshot(ctx, volumeParent, binding.AttemptID, expected.Generation, false,
		func(snapshot WorktreeVolumeSnapshot, command func(...string) *exec.Cmd, scratch string, checkout volumeCheckoutJournal) error {
			if snapshot.Volume.VolumeUUID != expected.VolumeUUID || string(snapshot.Volume.Fence) != expected.Fence ||
				snapshot.RootIdentity != expected.RootIdentity || snapshot.WorktreePath != expected.ReviewRoot ||
				filepath.Join(snapshot.Volume.WritablePath, "checkout", "worktree") != expected.WritableRoot ||
				checkout.Source != expected.Source || snapshot.BaseCommit != expected.BaseCommit || snapshot.Head != expected.BaseCommit ||
				snapshot.Tree != expected.Tree || snapshot.SnapshotIdentity != expected.Snapshot || (len(snapshot.Paths) != 0) != expected.HasChanges {
				return ErrWorktreeVolumeChanged
			}
			store, err := openPinnedVerificationStore(packStore, checkout.Source, filepath.Dir(snapshot.Volume.ImagePath))
			if err != nil {
				return err
			}
			defer store.Close()
			ref, err = storePinnedVerificationTree(ctx, store, scratch, snapshot.Tree, binding, command)
			return err
		})
	return ref, err
}
