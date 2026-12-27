package platform

import (
	"context"
	"errors"
	"slices"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

var syncWorktreePending = domain.Problem{Code: domain.PreconditionRequired, Message: "同步副本尚未确认，原工作树已保留。请重试原请求或核对清理范围"}
var syncWorktreeUnavailable = domain.Problem{Code: domain.PreconditionFailed, Message: "无法核实原任务工作树、负责人或授权，已保留原记录"}

func requireSyncAttempt(r domain.Reader, state worktreeReviewState, task domain.TaskDetails) error {
	a, t := state.attempt, state.turn
	if state.volume != nil || t.Receipt == nil || t.Receipt.NativeWorker != nil || t.Receipt.WorktreeVolumeLease != nil {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "原生验证工作树和隔离卷暂不支持同步，请保留原工作树"}
	}
	if err := checkWorktreeIdle(r, state); err != nil {
		return err
	}
	if _, err := r.NativeVerificationTree(t.Scope, a.ID); err == nil {
		return syncWorktreeUnavailable
	} else if !errors.Is(err, domain.NotFound) {
		return err
	}
	if task.Status == domain.TaskCompleted {
		return requireCompletedTaskAttempt(r, task, a, t)
	}
	if task.Status != domain.TaskOpen || task.PauseState == domain.TaskPauseRequested ||
		task.ID != a.TaskID || task.Revision != a.TaskRevision || task.ProjectID != a.ProjectID || task.ChannelID != a.ChannelID ||
		task.AssigneeMemberID != t.MemberID || task.Mandate == nil || task.Mandate.AssigneeMemberID != t.MemberID ||
		task.Assignment == nil || task.Assignment.Status != domain.AssignmentActive || task.Assignment.ID != a.AssignmentID ||
		task.Assignment.TaskID != task.ID || task.Assignment.MemberID != t.MemberID || task.Assignment.MandateID != task.Mandate.ID ||
		t.ID != a.TurnID || t.TaskID != task.ID || t.AcceptedAt == nil || t.Receipt.FinishedAt == nil || t.State != a.State || t.Receipt.State != t.State {
		return syncWorktreeUnavailable
	}
	if task.ActiveAttemptID != a.ID {
		current, err := r.Attempt(a.ProjectID, task.ActiveAttemptID)
		if err != nil || current.State != domain.RunNotStarted || current.ChannelID != a.ChannelID || current.TaskID != a.TaskID ||
			current.TaskRevision != a.TaskRevision || current.AssignmentID != a.AssignmentID {
			return syncWorktreeUnavailable
		}
		if source, err := r.InterruptedWorktreeSource(current); err != nil || source != a.ID {
			return syncWorktreeUnavailable
		}
	}
	if a.CancelRequestedAt != nil && t.CancelRequestedAt != nil && (a.State == domain.RunAborted || a.State == domain.RunSucceeded) {
		paused, err := r.InterruptedByPause(a)
		if err != nil {
			return err
		}
		if !paused {
			x, err := r.CurrentExecutorSwitch(a.AssignmentID)
			if err != nil || x.Status != domain.SwitchReady || x.AttemptID != a.ID || x.TurnID != t.ID || !x.Matches(task) {
				return syncWorktreeUnavailable
			}
		}
	} else if a.State != domain.RunSucceeded || a.CancelRequestedAt != nil || t.CancelRequestedAt != nil {
		return syncWorktreeUnavailable
	}
	if err := requireActiveScope(r, t.Scope); err != nil {
		return err
	}
	p, err := taskAuthority(r, t.Scope, task)
	if err != nil {
		return err
	}
	member, err := r.Member(t.Scope, t.MemberID)
	if err != nil || member.Status != domain.MemberActive || !policyWorkerAllowed(p, member.ID) {
		return domain.Forbidden
	}
	wake, err := r.Wakeup(t.WakeupID)
	if err != nil || wake.Scope != t.Scope || wake.State != domain.WakeupSettled || wake.AttemptID != a.ID || wake.TaskID != a.TaskID ||
		wake.MemberID != t.MemberID || wake.AssignmentID != a.AssignmentID || wake.DeliveryID != t.DeliveryID {
		return syncWorktreeUnavailable
	}
	return verifyAttemptActor(r, a, wake)
}

func requireNoPendingSync(owner domain.Attempt) error {
	if slices.ContainsFunc(owner.WorktreeSyncs, activePendingSync) {
		return syncWorktreePending
	}
	return nil
}

func recordWorktreeSyncRetry(tx domain.Transaction, task domain.TaskDetails, prior domain.ID, attempt domain.Attempt, notice domain.ID) error {
	failed, err := tx.Attempt(task.ProjectID, prior)
	if err != nil {
		return err
	}
	if err := requireNoPendingSync(failed); err != nil {
		return err
	}
	if failed.State != domain.RunNotStarted {
		return nil
	}
	source, err := tx.InterruptedWorktreeSource(failed)
	if err != nil || source == "" {
		return err
	}
	owner, err := tx.Attempt(task.ProjectID, source)
	if err != nil {
		return err
	}
	if err := requireNoPendingSync(owner); err != nil {
		return err
	}
	for _, record := range owner.WorktreeSyncs {
		if record.Status != domain.WorktreeSyncCurrent {
			continue
		}
		for _, a := range []domain.Attempt{failed, owner} {
			if a.TaskID != task.ID || a.ChannelID != task.ChannelID || a.TaskRevision != task.Revision || a.AssignmentID != attempt.AssignmentID {
				return syncWorktreeUnavailable
			}
		}
		return tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: domain.Scope{ProjectID: task.ProjectID, ChannelID: task.ChannelID}, ActorID: domain.LocalUser, Type: "worktree_sync_retry",
			EntityType: "worktree", EntityID: attempt.ID, CreatedAt: now(), Payload: auditPayload(map[string]any{
				"continued_from": owner.ID, "retry_of": failed.ID, "notice_id": notice,
				"mandate_id": task.Mandate.ID, "authority_generation": task.Mandate.AuthorityGeneration,
			})})
	}
	return nil
}

func readSyncPublication(r domain.Reader, scope domain.Scope, task domain.ID, merge domain.WorktreeMergeBinding) (domain.WorktreePublication, error) {
	var none domain.WorktreePublication
	p, err := r.WorktreePublication(scope, task, merge.Repository)
	if errors.Is(err, domain.NotFound) {
		return none, nil
	}
	if err != nil {
		return none, err
	}
	if p.Status == "pending" || p.Status == "uncertain" {
		return none, domain.Problem{Code: domain.PreconditionRequired, Message: "此仓库有待核对的发布，请先刷新原发布状态"}
	}
	if p.PreflightOnly && p.Status == "failed" && p.PublishedHead == "" && p.RemoteHead == "" && p.PullRequest == 0 && p.PRState == "" {
		return none, nil
	}
	published, ok := publicationBase(p)
	if !ok || published.Head != merge.Parent {
		return none, domain.Problem{Code: domain.Conflict, Message: "此仓库已发布。只能同步到已核对的任务分支最新提交，已有 PR 也须保持开放。请先刷新原发布状态"}
	}
	return published, nil
}

func (s *Service) verifySyncPublication(ctx context.Context, state worktreeReviewState, merge domain.WorktreeMergeBinding) error {
	blocked := domain.Problem{Code: domain.PreconditionFailed, Message: "无法核实已发布提交和原仓库的对应关系，请核对本地 Git 并刷新发布状态后再同步"}
	p, err := view(ctx, s, func(r domain.Reader) (domain.WorktreePublication, error) {
		p, err := readSyncPublication(r, state.turn.Scope, state.attempt.TaskID, merge)
		if err != nil || p.Head == "" {
			return p, err
		}
		original, err := readWorktreeReview(r, p.ProjectID, p.AttemptID)
		if err != nil || original.root != state.root || original.attempt.TaskRevision != state.attempt.TaskRevision ||
			checkPublicationSource(r, original, p.AttemptID, p) != nil {
			return p, blocked
		}
		return p, nil
	})
	if err != nil || p.Head == "" {
		return err
	}
	git, err := workspacefs.OpenPublicationGit(ctx, s.cfg.DataDir, state.root)
	if err != nil {
		return blocked
	}
	defer git.Close()
	if source, err := git.VerifiedSource(ctx, p); err != nil || source != merge.Parent {
		return blocked
	}
	return nil
}

func validSyncSeal(id domain.ID, seal domain.WorktreeSeal) bool {
	return worktreeRevision(id, workspacefs.WorktreePreview{Branch: seal.Branch, BaseCommit: seal.BaseCommit, Tree: seal.Tree}) == seal.Revision
}

func verifySyncHistory(r domain.Reader, record domain.WorktreeSyncRecord, seal domain.WorktreeSeal) error {
	seen := make(map[domain.ID]bool)
	for {
		if seen[record.TreeID] || record.Status == domain.WorktreeSyncPending || record.RootKey == "" ||
			!validSyncSeal(record.TreeID, seal) || record.Revision != seal.Revision || record.TargetCommit != seal.BaseCommit ||
			record.Worktree.BaseCommit != seal.BaseCommit || record.Merge.Parent != seal.BaseCommit || record.Merge.Tree != seal.Tree {
			return syncWorktreeUnavailable
		}
		seen[record.TreeID] = true
		prior, err := r.WorktreeSeal(record.ProjectID, record.PreviousTreeID)
		if err != nil {
			return err
		}
		merged := workspacefs.WorktreeThreeWay{Repository: record.Merge.Repository, Target: seal.BaseCommit, Tree: seal.Tree}
		if !validSyncSeal(record.PreviousTreeID, prior) || prior.Revision != record.PreviousRevision || prior.Branch != seal.Branch || prior.BaseCommit == seal.BaseCommit ||
			worktreeMergeVersion(prior, record.SourceKey, merged) != record.Merge.Version {
			return syncWorktreeUnavailable
		}
		if record.PreviousTreeID == record.OriginalTreeID {
			if record.PreviousKey != record.OriginalKey {
				return syncWorktreeUnavailable
			}
			return nil
		}
		previous, err := r.WorktreeSync(record.ProjectID, record.PreviousTreeID)
		if err != nil {
			return err
		}
		if previous.Status != domain.WorktreeSyncSuperseded || previous.RootKey != record.PreviousKey ||
			previous.OriginalTreeID != record.OriginalTreeID || previous.OriginalKey != record.OriginalKey ||
			previous.Scope != record.Scope || previous.TaskID != record.TaskID || previous.TaskRevision != record.TaskRevision ||
			previous.AttemptID != record.AttemptID || previous.RepositoryID != record.RepositoryID ||
			previous.SourceKey != record.SourceKey || previous.Merge.Repository != record.Merge.Repository {
			return syncWorktreeUnavailable
		}
		record, seal = previous, prior
	}
}

func reserveWorktreeSync(tx domain.Transaction, events *[]domain.Event, record *domain.WorktreeSyncRecord, idem domain.IdempotencyRecord) error {
	prior, err := tx.ReserveIdempotency(idem)
	if err != nil {
		return err
	}
	if prior == nil {
		if err := tx.InsertWorktreeSync(*record); err != nil {
			if errors.Is(err, domain.Conflict) {
				return domain.Problem{Code: domain.Conflict, Message: "同步记录已变化或仍有未确认的副本，请刷新后核对。重试同一次同步请使用原请求"}
			}
			return err
		}
		emit(events, domain.EventTask, record.Scope, record.TaskID)
		return nil
	}
	if prior.RecordID != record.TreeID || len(prior.Result) != 0 {
		return domain.Conflict
	}
	stored, err := tx.WorktreeSync(record.ProjectID, prior.RecordID)
	if err != nil {
		return err
	}
	record.RootKey = stored.RootKey
	if *record != stored {
		return syncWorktreeUnavailable
	}
	return requireNoPendingWorktreeDiscard(tx, record.ProjectID, record.TreeID)
}

func saveWorktreeSync(tx domain.Transaction, events *[]domain.Event, record domain.WorktreeSyncRecord, seal domain.WorktreeSeal, changed bool, idem domain.IdempotencyRecord) error {
	if !validSyncSeal(record.TreeID, seal) || record.Merge.Parent != seal.BaseCommit || record.Merge.Tree != seal.Tree || idem.RecordID != record.TreeID {
		return syncWorktreeUnavailable
	}
	if err := tx.ActivateWorktreeSync(record, seal.Revision); err != nil {
		return err
	}
	sealAudit := struct {
		domain.WorktreeSeal
		Changed bool `json:"changed"`
	}{seal, changed}
	result := record.WorktreeSyncResult
	result.Revision = seal.Revision
	for _, event := range []domain.AuditEvent{
		{ID: newID(), Scope: record.Scope, ActorID: domain.LocalUser, Type: "worktree_seal", EntityType: "worktree",
			EntityID: record.TreeID, Payload: auditPayload(sealAudit), CreatedAt: now()},
		{ID: newID(), Scope: record.Scope, ActorID: domain.LocalUser, Type: "worktree_synchronized", EntityType: "worktree",
			EntityID: record.PreviousTreeID, Payload: auditPayload(result), CreatedAt: now()},
	} {
		if err := tx.InsertAudit(event); err != nil {
			return err
		}
	}
	emit(events, domain.EventTask, record.Scope, record.TaskID)
	idem.Result = auditPayload(result)
	return tx.CompleteIdempotency(idem)
}
