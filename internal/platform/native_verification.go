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
	"agentworkspace/internal/scheduler"
	"agentworkspace/internal/workspacefs"
)

var nativeVerificationUnavailable = domain.Problem{Code: domain.PreconditionFailed, Message: "当前提交尚无同一版本的内核执行终态与固定代码快照"}

type preparedPinnedVerification struct {
	target domain.NativeVerificationTarget
	tree   *workspacefs.PinnedVerificationTree
	darwin bool
}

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
	if job.attempt.Worktree != nil || job.attempt.ID == "" || receipt.State != domain.RunSucceeded || strings.HasPrefix(job.wakeup.Reason, verifierPrefix) {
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

func nativeVerificationTreeForSubmission(r domain.Reader, scope domain.Scope, sub domain.Submission) (*domain.NativeVerificationTree, error) {
	a, err := r.Attempt(scope.ProjectID, sub.AttemptID)
	if err != nil {
		return nil, err
	}
	if a.Worktree == nil {
		return nativeNonWorktreeVerificationForSubmission(r, scope, a, sub)
	}
	if a.State != domain.RunSucceeded || a.TaskID != sub.TaskID || a.TaskRevision != sub.TaskRevision || a.TurnID == "" {
		return nil, nativeVerificationUnavailable
	}
	turn, err := r.Turn(a.TurnID)
	if err != nil {
		return nil, err
	}
	if turn.State != domain.RunSucceeded || turn.Scope != scope {
		return nil, nativeVerificationUnavailable
	}
	tree, err := r.NativeVerificationTree(scope, a.ID)
	if errors.Is(err, domain.NotFound) {
		return nil, nativeVerificationUnavailable
	}
	if err != nil {
		return nil, err
	}
	if tree.AuthorVolume != (domain.DarwinVerificationAuthor{}) {
		volume, err := readWorktreeVolume(r, turn, a.ID)
		if err != nil {
			return nil, err
		}
		if volume == nil || !matchingDarwinAuthor(turn, a, *volume, turn.Receipt) || tree.AuthorVolume != darwinAuthorVolume(*volume) ||
			tree.Seal != worktreeSealFromPreview(a.ID, workspacefs.WorktreePreview{Branch: volume.Branch, BaseCommit: volume.BaseCommit, Tree: volume.Tree}, volume) {
			return nil, nativeVerificationUnavailable
		}
	} else {
		record, err := matchedNativeWorker(r, turn, turn.Receipt)
		if errors.Is(err, domain.NotFound) {
			return nil, nativeVerificationUnavailable
		}
		if err != nil {
			return nil, err
		}
		if !workerOwnsVerificationSource(record, a.Worktree.Path) {
			return nil, nativeVerificationUnavailable
		}
	}
	submitted, err := r.SubmissionWorktreeRevision(scope.ProjectID, sub.ID)
	if err != nil {
		return nil, err
	}
	executed, err := r.WorktreeRevision(scope.ProjectID, a.ID)
	if err != nil {
		return nil, err
	}
	if tree.Scope != scope || tree.TaskID != sub.TaskID || tree.TaskRevision != sub.TaskRevision || tree.AttemptID != a.ID ||
		tree.AuthorTurnID != turn.ID || tree.Seal.BaseCommit != a.Worktree.BaseCommit || tree.Seal.Revision == "" ||
		tree.Seal.Revision != submitted || tree.Seal.Revision != executed || tree.Seal.Tree != tree.Pack.Tree ||
		len(tree.Pack.SHA256) != 64 || tree.Pack.Size <= 0 {
		return nil, nativeVerificationUnavailable
	}
	pin, err := r.NativeVerificationSubmission(scope, sub.ID)
	if errors.Is(err, domain.NotFound) || (err == nil && pin != makeNativeVerificationTarget("", sub.ID, tree)) {
		return nil, nativeVerificationUnavailable
	}
	if err != nil {
		return nil, err
	}
	return &tree, nil
}

func nonWorktreeSubmissionRequiresSnapshot(r domain.Reader, scope domain.Scope, task domain.TaskDetails, a domain.Attempt, sub domain.Submission) (bool, error) {
	if a.TurnID != "" {
		if _, err := r.NativeWorkerRecord(scope, a.TurnID); err == nil {
			return true, nil
		} else if !errors.Is(err, domain.NotFound) {
			return false, err
		}
		ops, err := r.Operations(a.TurnID)
		if err != nil {
			return false, err
		}
		if len(ops) > 0 {
			return true, nil
		}
	}
	return task.WorkspaceWrite && len(sub.Artifacts) == 0, nil
}

func nativeNonWorktreeVerificationForSubmission(r domain.Reader, scope domain.Scope, a domain.Attempt, sub domain.Submission) (*domain.NativeVerificationTree, error) {
	task, err := r.Task(scope, sub.TaskID)
	if err != nil {
		return nil, err
	}
	if task.Mandate == nil || len(task.Mandate.GrantIDs) == 0 {
		return nil, nil
	}
	if a.TaskID != sub.TaskID || a.TaskRevision != sub.TaskRevision {
		return nil, nativeVerificationUnavailable
	}
	requiresSnapshot, err := nonWorktreeSubmissionRequiresSnapshot(r, scope, task, a, sub)
	if err != nil {
		return nil, err
	}
	tree, err := r.NativeVerificationTree(scope, a.ID)
	if errors.Is(err, domain.NotFound) {
		if requiresSnapshot {
			return nil, nativeVerificationUnavailable
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if a.State != domain.RunSucceeded || a.TurnID == "" {
		return nil, nativeVerificationUnavailable
	}
	turn, err := r.Turn(a.TurnID)
	if err != nil {
		return nil, err
	}
	if turn.State != domain.RunSucceeded || turn.Scope != scope {
		return nil, nativeVerificationUnavailable
	}
	if tree.SnapshotKind != domain.VerificationSnapshotDirectory || tree.Scope != scope || tree.TaskID != sub.TaskID ||
		tree.TaskRevision != sub.TaskRevision || tree.AttemptID != a.ID || tree.AuthorTurnID != turn.ID ||
		tree.Seal.BaseCommit != "" || tree.Seal.Revision == "" || tree.Seal.Tree != tree.Pack.Tree ||
		len(tree.Pack.SHA256) != 64 || tree.Pack.Size <= 0 {
		return nil, nativeVerificationUnavailable
	}
	_, workerErr := r.NativeWorkerRecord(scope, a.TurnID)
	if workerErr != nil && !errors.Is(workerErr, domain.NotFound) {
		return nil, workerErr
	}
	if workerErr == nil || (turn.Receipt != nil && turn.Receipt.NativeWorker != nil) {
		if _, err := matchedNativeWorker(r, turn, turn.Receipt); errors.Is(err, domain.NotFound) {
			return nil, nativeVerificationUnavailable
		} else if err != nil {
			return nil, err
		}
	}
	pin, err := r.NativeVerificationSubmission(scope, sub.ID)
	if errors.Is(err, domain.NotFound) || (err == nil && pin != makeNativeVerificationTarget("", sub.ID, tree)) {
		return nil, nativeVerificationUnavailable
	}
	if err != nil {
		return nil, err
	}
	return &tree, nil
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
		ThreadID domain.ID `json:"thread_id"`
		Data     any       `json:"data"`
	}{ThreadID: scope.ThreadID, Data: data}
	return tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: scope, ActorID: domain.Platform, Type: kind,
		EntityType: entity, EntityID: id, Payload: auditPayload(payload), CreatedAt: now()})
}

func makeNativeVerificationTarget(requestID, submissionID domain.ID, tree domain.NativeVerificationTree) domain.NativeVerificationTarget {
	return domain.NativeVerificationTarget{RequestID: requestID, SubmissionID: submissionID, Revision: tree.Seal.Revision, Pack: tree.Pack}
}

func supportsPinnedVerifier(transport domain.Provider, status domain.ProviderStatus) bool {
	provider, ok := transport.(domain.NativeVerificationProvider)
	return ok && provider.SupportsNativeVerification(status.ID) && status.NativeExecution != nil && status.NativeExecution.Ready
}

func (s *Service) preparePinnedVerifier(ctx context.Context, job run) (*preparedPinnedVerification, *domain.NativeExecutionScope, error) {
	work, err := view(ctx, s, func(r domain.Reader) (verificationWork, error) {
		t, err := r.Turn(job.turn.ID)
		if err != nil {
			return verificationWork{}, err
		}
		if t.State != domain.RunStarting || t.ClaimToken != job.turn.ClaimToken || t.Scope != job.turn.Scope || t.MemberID != job.member.ID {
			return verificationWork{}, domain.PreconditionFailed
		}
		return currentVerificationWork(r, access{turn: t, wakeup: job.wakeup, member: job.member})
	})
	if err != nil || work.tree == nil {
		return nil, nil, err
	}
	if !supportsPinnedVerifier(job.node.Transport, s.nodeProviderStatus(job.node, job.member.ProviderID)) {
		return nil, nil, domain.Problem{Code: domain.Unavailable, Message: "该验证成员没有就绪的只读内核运行器"}
	}
	dir := s.verifierMaterializeDir()
	if err := s.prepareVerificationDirectory(dir); err != nil {
		return nil, nil, err
	}
	target := makeNativeVerificationTarget(work.request.ID, work.submission.ID, *work.tree)
	pin := snapshotBinding(work.tree.Scope, work.tree.TaskID, work.tree.AttemptID)
	tree, err := workspacefs.MaterializePinnedVerification(ctx, s.verifierPackDir(), dir, workspacefs.PinnedVerificationRef(target.Pack), pin)
	if err != nil {
		return nil, nil, domain.Problem{Code: domain.PreconditionFailed, Message: "无法核验独立验证的固定代码快照"}
	}
	prepared := &preparedPinnedVerification{target: target, tree: tree}
	return prepared, verifiedNativeScope(job.project.NodeID, *prepared), nil
}

func verifiedNativeScope(node domain.ExecutionNodeID, plan preparedPinnedVerification) *domain.NativeExecutionScope {
	return &domain.NativeExecutionScope{NodeID: node, WorkingDir: plan.tree.Path,
		Roots: []domain.NativeExecutionRoot{{GrantID: plan.target.RequestID, ResourceKey: plan.tree.ResourceKey, Path: plan.tree.Path}}}
}

func revalidatePinnedVerifier(r domain.Reader, job run, plan preparedPinnedVerification) (*domain.NativeExecutionScope, domain.DarwinVerificationAuthority, error) {
	var empty domain.DarwinVerificationAuthority
	t, err := r.Turn(job.turn.ID)
	if err != nil {
		return nil, empty, err
	}
	if t.ClaimToken != job.turn.ClaimToken || t.Scope != job.turn.Scope || t.MemberID != job.member.ID ||
		t.WakeupID != job.wakeup.ID || (t.State != domain.RunStarting && t.State != domain.RunRunning) {
		return nil, empty, domain.PreconditionFailed
	}
	w, err := r.Wakeup(t.WakeupID)
	if err != nil {
		return nil, empty, err
	}
	m, err := r.Member(t.Scope, t.MemberID)
	if err != nil {
		return nil, empty, err
	}
	if w.State != domain.WakeupClaimed || m.ProviderID != job.member.ProviderID {
		return nil, empty, domain.PreconditionFailed
	}
	work, err := currentVerificationWork(r, access{turn: t, wakeup: w, member: m})
	if err != nil {
		return nil, empty, err
	}
	if work.tree == nil || makeNativeVerificationTarget(work.request.ID, work.submission.ID, *work.tree) != plan.target {
		return nil, empty, nativeVerificationUnavailable
	}
	p, err := r.Project(t.ProjectID)
	if err != nil {
		return nil, empty, err
	}
	if err := checkWorktreeRoot(plan.tree.Path, plan.tree.ResourceKey); err != nil {
		return nil, empty, err
	}
	return verifiedNativeScope(p.NodeID, plan), darwinVerificationAuthority(t, work), nil
}

func recordNativeVerificationCommand(tx domain.Transaction, job run, planned *preparedPinnedVerification, command domain.NativeVerificationCommand) error {
	if planned == nil || command.ItemID == "" || len(command.ItemID) > 128 || len(command.CommandSHA256) != 64 {
		return domain.PreconditionFailed
	}
	scope, authority, err := revalidatePinnedVerifier(tx, job, *planned)
	if err != nil {
		return err
	}
	if planned.darwin {
		record, err := tx.DarwinVerificationRecord(job.turn.Scope, job.turn.ID)
		if err != nil {
			return err
		}
		expected := domain.DarwinVerificationRecord{Target: planned.target, Scope: *scope, Authority: authority, Lease: record.Lease}
		if record.Lease == nil || !sameDarwinVerificationRecord(record, expected) || !darwinVerificationLeaseMatches(record, *record.Lease) {
			return nativeVerificationUnavailable
		}
	} else {
		armed, err := tx.NativeWorkerRecord(job.turn.Scope, job.turn.ID)
		if err != nil {
			return err
		}
		if armed.Scope.Fingerprint() != scope.Fingerprint() || armed.Lease.ScopeHash != scope.Fingerprint() {
			return nativeVerificationUnavailable
		}
	}
	payload := struct {
		ThreadID     domain.ID `json:"thread_id"`
		RequestID    domain.ID `json:"request_id"`
		SubmissionID domain.ID `json:"submission_id"`
		domain.NativeVerificationCommand
	}{ThreadID: job.turn.ThreadID, RequestID: planned.target.RequestID, SubmissionID: planned.target.SubmissionID, NativeVerificationCommand: command}
	return tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: job.turn.Scope, ActorID: domain.Platform,
		Type: domain.NativeVerificationCommandEvent, EntityType: "turn", EntityID: job.turn.ID, Payload: auditPayload(payload), CreatedAt: now()})
}

func (s *Service) releasePinnedVerifier(ctx context.Context, turnID domain.ID, plan *preparedPinnedVerification) {
	if plan == nil {
		return
	}
	turn, err := view(ctx, s, func(r domain.Reader) (domain.Turn, error) { return r.Turn(turnID) })
	if err != nil || !scheduler.ProvenTerminal(turn.State) {
		_ = plan.tree.Retain()
		return
	}
	if plan.darwin {
		record, err := view(ctx, s, func(r domain.Reader) (domain.DarwinVerificationRecord, error) {
			return r.DarwinVerificationRecord(turn.Scope, turnID)
		})
		if err == nil {
			_ = plan.tree.Retain()
			s.cleanupDarwinVerification(ctx, record)
			return
		}
		if !errors.Is(err, domain.NotFound) {
			_ = plan.tree.Retain()
			return
		}
	}
	_ = plan.tree.Close()
}

func nativeVerificationPassed(r domain.Reader, turn domain.Turn, check domain.Verification, tree domain.NativeVerificationTree) (bool, error) {
	if turn.State != domain.RunSucceeded {
		return false, nil
	}
	if turn.Receipt != nil && turn.Receipt.DarwinVerification != nil {
		record, err := r.DarwinVerificationRecord(turn.Scope, turn.ID)
		if errors.Is(err, domain.NotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !darwinVerificationTerminal(record, turn, turn.Receipt) || record.Target != makeNativeVerificationTarget(check.RequestID, check.SubmissionID, tree) || record.Authority.PolicyID != check.PolicyID {
			return false, nil
		}
		wake, err := r.Wakeup(turn.WakeupID)
		if err != nil {
			return false, err
		}
		member, err := r.Member(turn.Scope, turn.MemberID)
		if err != nil {
			return false, err
		}
		work, err := currentVerificationWork(r, access{turn: turn, wakeup: wake, member: member})
		if errors.Is(err, domain.NotFound) || errors.Is(err, domain.Forbidden) || errors.Is(err, domain.PreconditionFailed) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if darwinVerificationAuthority(turn, work) != record.Authority {
			return false, nil
		}
	} else {
		record, err := matchedNativeWorker(r, turn, turn.Receipt)
		if errors.Is(err, domain.NotFound) || errors.Is(err, domain.PreconditionFailed) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if len(record.Scope.Roots) != 1 || record.Scope.Roots[0].Writable || record.Scope.Roots[0].GrantID != check.RequestID ||
			record.Scope.Roots[0].Path != record.Scope.WorkingDir {
			return false, nil
		}
	}
	pin, err := r.NativeVerificationTarget(turn.Scope, check.RequestID)
	if errors.Is(err, domain.NotFound) || (err == nil && pin != makeNativeVerificationTarget(check.RequestID, check.SubmissionID, tree)) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return r.SuccessfulNativeVerificationCommand(turn.Scope, turn.ID, check.RequestID)
}
