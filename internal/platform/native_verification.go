package platform

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

var nativeVerificationUnavailable = domain.Problem{Code: domain.PreconditionFailed, Message: "当前轮次的内核终态与代码快照尚未核对一致"}

func snapshotBinding(scope domain.Scope, taskID, attemptID domain.ID) workspacefs.PinnedVerificationBinding {
	return workspacefs.PinnedVerificationBinding{Scope: scope, TaskID: taskID, AttemptID: attemptID}
}

func (s *Service) verifierPackDir() string {
	return filepath.Join(s.cfg.DataDir, "verification-packs")
}

func (s *Service) prepareVerificationDirectory(path string) error {
	if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	parent, err := os.Open(s.cfg.DataDir)
	if err != nil {
		return err
	}
	return errors.Join(parent.Sync(), parent.Close())
}

func matchedNativeWorker(r domain.Reader, turn domain.Turn, receipt *domain.ExecutionReceipt) (domain.NativeWorkerRecord, error) {
	var empty domain.NativeWorkerRecord
	if receipt == nil || receipt.NativeWorker == nil || !receipt.NativeWorker.Drained {
		return empty, nativeVerificationUnavailable
	}
	record, err := r.NativeWorkerRecord(turn.Scope, turn.ID)
	if err != nil {
		return empty, err
	}
	if record.Lease != receipt.NativeWorker.Lease || record.Lease.ScopeHash != record.Scope.Fingerprint() ||
		turn.Process.BootID != record.Lease.Worker.BootID {
		return empty, nativeVerificationUnavailable
	}
	return record, nil
}

func (s *Service) captureAuthorVerificationTree(ctx context.Context, job run, receipt domain.ExecutionReceipt, planned *domain.NativeExecutionScope) (domain.NativeVerificationTree, error) {
	var empty domain.NativeVerificationTree
	if job.attempt.Worktree == nil || planned == nil || receipt.State != domain.RunSucceeded ||
		receipt.NativeWorker == nil || !receipt.NativeWorker.Drained {
		return empty, nil
	}
	source, err := job.node.ResolveRoot(job.project.RootPath)
	if err != nil {
		return empty, err
	}
	err = s.read(ctx, func(r domain.Reader) error {
		turn, err := r.Turn(job.turn.ID)
		if err != nil {
			return err
		}
		if turn.ClaimToken != job.turn.ClaimToken || turn.Scope != job.turn.Scope || turn.State != domain.RunRunning {
			return nativeVerificationUnavailable
		}
		record, err := matchedNativeWorker(r, turn, &receipt)
		if err != nil {
			return err
		}
		if record.Scope.Fingerprint() != planned.Fingerprint() || !workerOwnsVerificationSource(record, job.attempt.Worktree.Path) {
			return nativeVerificationUnavailable
		}
		if err := checkVerificationAuthorGrant(r, turn, job.attempt, job.project.RootPath); err != nil {
			return err
		}
		for _, root := range record.Scope.Roots {
			if root.Writable && root.Path == job.attempt.Worktree.Path {
				return checkWorktreeRoot(root.Path, root.ResourceKey)
			}
		}
		return nativeVerificationUnavailable
	})
	if err != nil {
		return empty, err
	}
	store := s.verifierPackDir()
	if err := s.prepareVerificationDirectory(store); err != nil {
		return empty, err
	}
	pin := snapshotBinding(job.turn.Scope, job.attempt.TaskID, job.attempt.ID)
	preview, ref, err := workspacefs.SealPinnedVerification(ctx, source.LocalPath, filepath.Join(s.cfg.DataDir, "worktrees"), store, pin, *job.attempt.Worktree)
	if err != nil {
		return empty, err
	}
	seal := domain.WorktreeSeal{Branch: preview.Branch, BaseCommit: preview.BaseCommit, Tree: preview.Tree, Revision: worktreeRevision(job.attempt.ID, preview)}
	return domain.NativeVerificationTree{Scope: job.turn.Scope, TaskID: job.attempt.TaskID, TaskRevision: job.attempt.TaskRevision,
		AttemptID: job.attempt.ID, AuthorTurnID: job.turn.ID, Seal: seal, Pack: domain.VerificationTreeRef(ref)}, nil
}

func checkVerificationAuthorGrant(r domain.Reader, turn domain.Turn, attempt domain.Attempt, source string) error {
	task, err := r.Task(turn.Scope, attempt.TaskID)
	if err != nil {
		return err
	}
	if task.Mandate == nil || task.ActiveAttemptID != attempt.ID || task.Revision != attempt.TaskRevision {
		return nativeVerificationUnavailable
	}
	if _, err := taskAuthority(r, turn.Scope, task); err != nil {
		return err
	}
	sources, err := taskProjectRoots(r, turn.Scope, task, turn.MemberID)
	if err != nil {
		return err
	}
	for _, sourceRoot := range sources {
		if sourceRoot.ResolvedRoot == source && sourceRoot.MemberID == turn.MemberID {
			_, err := checkedProjectRoot(r, sourceRoot)
			return err
		}
	}
	return nativeVerificationUnavailable
}

func workerOwnsVerificationSource(record domain.NativeWorkerRecord, worktree string) bool {
	for _, root := range record.Scope.Roots {
		if root.Writable && root.Path == worktree {
			return true
		}
	}
	return false
}

func writeTerminalNativeVerificationTree(tx domain.Transaction, scope domain.Scope, tree domain.NativeVerificationTree) error {
	payload := struct {
		Data domain.NativeVerificationTree `json:"data"`
	}{Data: tree}
	return tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: scope, ActorID: domain.Platform, Type: domain.NativeVerificationTreeEvent,
		EntityType: "worktree", EntityID: tree.AttemptID, Payload: auditPayload(payload), CreatedAt: now()})
}
