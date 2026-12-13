package platform

import (
	"context"
	"log/slog"
	"strings"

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

func darwinVerificationLeaseMatches(record domain.DarwinVerificationRecord, lease domain.DarwinVerificationLease) bool {
	return record.Target == lease.Target && len(record.Scope.Roots) == 1 && !record.Scope.Roots[0].Writable &&
		record.Scope.Roots[0].GrantID == record.Target.RequestID && record.Scope.Roots[0].Path == record.Scope.WorkingDir &&
		record.Scope.Fingerprint() == lease.ScopeHash
}

func sameDarwinVerificationRecord(a, b domain.DarwinVerificationRecord) bool {
	return a.Target == b.Target && a.Authority == b.Authority && a.Scope.Fingerprint() == b.Scope.Fingerprint() &&
		(a.Lease == nil && b.Lease == nil || a.Lease != nil && b.Lease != nil && *a.Lease == *b.Lease)
}

func darwinUnlaunchedVerification(turn domain.Turn, record *domain.DarwinVerificationRecord) bool {
	boot, gated := strings.CutPrefix(turn.Process.BootID, gatedLaunchBootPrefix)
	return record != nil && record.Lease == nil && gated && boot != "" && turn.Process == (domain.ProcessIdentity{BootID: turn.Process.BootID}) && turn.AcceptedAt == nil && turn.Receipt == nil
}

func (s *Service) inspectDarwinVerificationReconciliation(ctx context.Context, turn domain.Turn, record domain.DarwinVerificationRecord) error {
	node, err := s.scopedExecutionNode(ctx, turn.ProjectID)
	if err != nil || node.ID != record.Scope.NodeID {
		return domain.PreconditionFailed
	}
	if darwinUnlaunchedVerification(turn, &record) {
		return nil
	}
	if record.Lease == nil {
		if turn.Process.PID <= 1 {
			return domain.PreconditionFailed
		}
		state, err := node.Transport.Inspect(ctx, turn.Process)
		if err != nil {
			return err
		}
		if state != domain.ProcessAbsent {
			return domain.PreconditionFailed
		}
		return nil
	}
	if record.Lease.Control != turn.Process || !darwinVerificationLeaseMatches(record, *record.Lease) {
		return domain.PreconditionFailed
	}
	p, ok := node.Transport.(domain.DarwinVerificationProvider)
	if !ok {
		return domain.Unavailable
	}
	state, err := p.InspectDarwinVerification(ctx, *record.Lease)
	if err != nil {
		return err
	}
	if state != domain.ProcessAbsent {
		return domain.PreconditionFailed
	}
	return nil
}

func (s *Service) cleanupDarwinVerification(ctx context.Context, record domain.DarwinVerificationRecord) {
	node, err := s.executionNode(record.Scope.NodeID)
	if err != nil {
		return
	}
	if record.Lease != nil {
		p, ok := node.Transport.(domain.DarwinVerificationProvider)
		if !ok {
			return
		}
		if err := p.CleanupDarwinVerification(ctx, *record.Lease); err != nil {
			slog.Warn("无法回收 macOS 验证运行目录", "error", err)
			return
		}
	}
	if len(record.Scope.Roots) != 1 || record.Scope.Roots[0].Writable || record.Scope.Roots[0].Path != record.Scope.WorkingDir {
		return
	}
	if err := workspacefs.CleanupPinnedVerificationTree(s.verifierMaterializeDir(), record.Scope.WorkingDir, record.Scope.Roots[0].ResourceKey); err != nil {
		slog.Warn("无法回收 macOS 验证固定代码目录", "error", err)
	}
}
