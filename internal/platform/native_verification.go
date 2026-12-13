package platform

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

var nativeVerificationUnavailable = domain.Problem{Code: domain.PreconditionFailed, Message: "当前提交尚无同一版本的内核执行终态与固定代码快照"}

func snapshotBinding(scope domain.Scope, taskID, attemptID domain.ID) workspacefs.PinnedVerificationBinding {
	return workspacefs.PinnedVerificationBinding{Scope: scope, TaskID: taskID, AttemptID: attemptID}
}

func (s *Service) verifierPackDir() string {
	return filepath.Join(s.cfg.DataDir, "verification-packs")
}

func (s *Service) verifierMaterializeDir() string {
	return filepath.Join(s.cfg.DataDir, "verification-trees")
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
	grants, err := taskGrants(r, turn.Scope, task, turn.MemberID)
	if err != nil {
		return err
	}
	for _, grant := range grants {
		if grant.ResolvedRoot == source && usableGrant(grant, turn.MemberID, true) {
			_, err := checkedGrantRoot(r, grant)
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

func nonWorktreeRevision(attemptID domain.ID, tree, manifestSHA string) string {
	return hash(strings.Join([]string{"directory", string(attemptID), tree, manifestSHA}, "\x00"))
}

func nonWorktreeVerificationGrant(r domain.Reader, turn domain.Turn, task domain.TaskDetails, project domain.Project) (domain.WorkspaceGrant, bool, error) {
	var empty domain.WorkspaceGrant
	if task.Mandate == nil || len(task.Mandate.GrantIDs) == 0 {
		return empty, false, nil
	}
	grants, err := taskGrants(r, turn.Scope, task, turn.MemberID)
	if err != nil {
		return empty, false, err
	}
	usable := make([]domain.WorkspaceGrant, 0, len(grants))
	for _, grant := range grants {
		if usableGrant(grant, turn.MemberID, task.WorkspaceWrite) {
			usable = append(usable, grant)
		}
	}
	if len(usable) == 0 {
		if task.WorkspaceWrite {
			return empty, false, nativeVerificationUnavailable
		}
		return empty, false, nil
	}
	slices.SortFunc(usable, func(a, b domain.WorkspaceGrant) int {
		aProject := a.ResolvedRoot == project.RootPath
		bProject := b.ResolvedRoot == project.RootPath
		if aProject != bProject {
			if aProject {
				return -1
			}
			return 1
		}
		if byPath := cmp.Compare(a.ResolvedRoot, b.ResolvedRoot); byPath != 0 {
			return byPath
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return usable[0], true, nil
}

func (s *Service) captureNonWorktreeVerificationTree(ctx context.Context, job run, receipt domain.ExecutionReceipt, planned *domain.NativeExecutionScope) (domain.NativeVerificationTree, error) {
	var empty domain.NativeVerificationTree
	if job.attempt.Worktree != nil || job.attempt.ID == "" || receipt.State != domain.RunSucceeded {
		return empty, nil
	}
	var sourceRoot NodeRoot
	var hasGrant bool
	err := s.read(ctx, func(r domain.Reader) error {
		turn, err := r.Turn(job.turn.ID)
		if err != nil {
			return err
		}
		if turn.ClaimToken != job.turn.ClaimToken || turn.Scope != job.turn.Scope || turn.State != domain.RunRunning {
			return nativeVerificationUnavailable
		}
		task, err := r.Task(turn.Scope, job.attempt.TaskID)
		if err != nil {
			return err
		}
		if task.Mandate == nil || len(task.Mandate.GrantIDs) == 0 ||
			(task.Status != domain.TaskOpen && task.Status != domain.TaskSubmitted) ||
			task.Assignment == nil || task.Assignment.MemberID != turn.MemberID ||
			task.ActiveAttemptID != job.attempt.ID || task.Revision != job.attempt.TaskRevision {
			return nil
		}
		if _, err := taskAuthority(r, turn.Scope, task); err != nil {
			return err
		}
		grant, ok, err := nonWorktreeVerificationGrant(r, turn, task, job.project)
		if err != nil || !ok {
			return err
		}
		hasGrant = true
		sourceRoot, err = checkedGrantRoot(r, grant)
		if err != nil {
			return err
		}
		if planned != nil {
			record, err := matchedNativeWorker(r, turn, &receipt)
			if err != nil {
				return err
			}
			if record.Scope.Fingerprint() != planned.Fingerprint() {
				return nativeVerificationUnavailable
			}
			for _, root := range record.Scope.Roots {
				if root.Path == sourceRoot.LocalPath && (!task.WorkspaceWrite || root.Writable) {
					return nil
				}
			}
			return nativeVerificationUnavailable
		}
		return nil
	})
	if err != nil || !hasGrant {
		return empty, err
	}
	store := s.verifierPackDir()
	if err := s.prepareVerificationDirectory(store); err != nil {
		return empty, err
	}
	pin := snapshotBinding(job.turn.Scope, job.attempt.TaskID, job.attempt.ID)
	ref, err := workspacefs.SealPinnedDirectorySnapshot(ctx, sourceRoot.LocalPath, store, pin)
	if err != nil {
		return empty, err
	}
	seal := domain.WorktreeSeal{Tree: ref.Tree, Revision: nonWorktreeRevision(job.attempt.ID, ref.Tree, ref.SHA256)}
	return domain.NativeVerificationTree{
		Scope: job.turn.Scope, TaskID: job.attempt.TaskID, TaskRevision: job.attempt.TaskRevision,
		AttemptID: job.attempt.ID, AuthorTurnID: job.turn.ID, SnapshotKind: domain.VerificationSnapshotDirectory,
		Seal: seal, Pack: domain.VerificationTreeRef(ref),
	}, nil
}

func writeNativeVerificationSubmission(tx domain.Transaction, scope domain.Scope, sub domain.Submission, tree domain.NativeVerificationTree) error {
	if tree.Scope != scope || tree.AttemptID != sub.AttemptID || tree.TaskID != sub.TaskID || tree.TaskRevision != sub.TaskRevision {
		return nativeVerificationUnavailable
	}
	if tree.SnapshotKind == "" {
		revision, err := tx.SubmissionWorktreeRevision(scope.ProjectID, sub.ID)
		if err != nil || revision != tree.Seal.Revision {
			return err
		}
	}
	pin := makeNativeVerificationTarget("", sub.ID, tree)
	return insertNativeVerificationAudit(tx, scope, "submission", sub.ID, domain.NativeVerificationSubmissionEvent, pin)
}

func writeTerminalNativeVerificationTree(tx domain.Transaction, scope domain.Scope, tree domain.NativeVerificationTree) error {
	if err := insertNativeVerificationAudit(tx, scope, "worktree", tree.AttemptID, domain.NativeVerificationTreeEvent, tree); err != nil {
		return err
	}
	task, err := tx.Task(scope, tree.TaskID)
	if err != nil {
		return err
	}
	if task.Revision != tree.TaskRevision || task.ActiveAttemptID != tree.AttemptID ||
		task.Status != domain.TaskSubmitted || task.CurrentSubmissionID == "" {
		return nil
	}
	sub, err := tx.Submission(scope, task.CurrentSubmissionID)
	if err != nil {
		return err
	}
	return writeNativeVerificationSubmission(tx, scope, sub, tree)
}

func attachNativeVerificationSubmission(tx domain.Transaction, attempt domain.Attempt, sub domain.Submission) error {
	if attempt.State != domain.RunSucceeded || attempt.TurnID == "" {
		return nil
	}
	turn, err := tx.Turn(attempt.TurnID)
	if err != nil {
		return err
	}
	tree, err := tx.NativeVerificationTree(turn.Scope, attempt.ID)
	if errors.Is(err, domain.NotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return writeNativeVerificationSubmission(tx, turn.Scope, sub, tree)
}

func insertNativeVerificationAudit(tx domain.Transaction, scope domain.Scope, entity string, id domain.ID, kind string, data any) error {
	payload := struct {
		Data any `json:"data"`
	}{Data: data}
	return tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: scope, ActorID: domain.Platform, Type: kind,
		EntityType: entity, EntityID: id, Payload: auditPayload(payload), CreatedAt: now()})
}

func makeNativeVerificationTarget(requestID, submissionID domain.ID, tree domain.NativeVerificationTree) domain.NativeVerificationTarget {
	return domain.NativeVerificationTarget{RequestID: requestID, SubmissionID: submissionID, Revision: tree.Seal.Revision, Pack: tree.Pack}
}
