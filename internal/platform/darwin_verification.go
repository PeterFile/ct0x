package platform

import (
	"context"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

func darwinAuthorVolume(record domain.WorktreeVolumeRecord) domain.DarwinVerificationAuthor {
	return domain.DarwinVerificationAuthor{Generation: record.Generation, VolumeUUID: record.VolumeUUID, RootIdentity: record.RootIdentity,
		Fence: record.Fence, Snapshot: record.Snapshot}
}

func matchingDarwinAuthor(turn domain.Turn, attempt domain.Attempt, record domain.WorktreeVolumeRecord, receipt *domain.ExecutionReceipt) bool {
	return attempt.Worktree != nil && receipt != nil && receipt.WorktreeVolumeLease != nil && record.Lease != nil &&
		record.Generation != "" && record.VolumeUUID != "" && record.RootIdentity != "" && record.Fence != "" && record.Snapshot != "" && record.Tree != "" &&
		record.TurnID == turn.ID && turn.Process == record.Lease.Control && *record.Lease == *receipt.WorktreeVolumeLease &&
		record.WritableRoot == attempt.Worktree.Path && record.BaseCommit == attempt.Worktree.BaseCommit
}

func (s *Service) captureDarwinAuthorVerificationTree(ctx context.Context, job run, receipt domain.ExecutionReceipt, volume volumeCompletion) (domain.NativeVerificationTree, error) {
	var empty domain.NativeVerificationTree
	if !volume.sealed || receipt.WorktreeVolumeLease == nil || volume.after.Source != job.project.RootPath {
		return empty, nil
	}
	err := s.read(ctx, func(r domain.Reader) error {
		turn, err := r.Turn(job.turn.ID)
		if err != nil {
			return err
		}
		if turn.ClaimToken != job.turn.ClaimToken || turn.Scope != job.turn.Scope || turn.State != domain.RunRunning ||
			!matchingDarwinAuthor(turn, job.attempt, volume.after, &receipt) {
			return nativeVerificationUnavailable
		}
		return checkVerificationAuthorGrant(r, turn, job.attempt, job.project.RootPath)
	})
	if err != nil {
		return empty, err
	}
	return s.sealDarwinAuthorVerificationTree(ctx, job.turn, job.attempt, volume.after, volume.seal)
}

func (s *Service) sealDarwinAuthorVerificationTree(ctx context.Context, turn domain.Turn, attempt domain.Attempt, volume domain.WorktreeVolumeRecord, seal domain.WorktreeSeal) (domain.NativeVerificationTree, error) {
	var empty domain.NativeVerificationTree
	store := s.verifierPackDir()
	if err := s.prepareVerificationDirectory(store); err != nil {
		return empty, err
	}
	ref, err := workspacefs.SealWorktreeVolumeVerification(ctx, s.worktreeVolumesDir(), store, snapshotBinding(turn.Scope, attempt.TaskID, attempt.ID), volume)
	if err != nil {
		return empty, err
	}
	if ref.Tree != seal.Tree || seal.Revision == "" {
		return empty, nativeVerificationUnavailable
	}
	return domain.NativeVerificationTree{Scope: turn.Scope, TaskID: attempt.TaskID, TaskRevision: attempt.TaskRevision, AttemptID: attempt.ID,
		AuthorTurnID: turn.ID, Seal: seal, Pack: domain.VerificationTreeRef(ref), AuthorVolume: darwinAuthorVolume(volume)}, nil
}
