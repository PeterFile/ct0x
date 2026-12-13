package platform

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/scheduler"
	"agentworkspace/internal/workspacefs"
)

const worktreeDiscardConfirmation = "丢弃"

type discardWorktreeState struct {
	worktreeReviewState
	project domain.Project
	task    domain.TaskDetails
	record  domain.WorktreeDiscardRecord
}

func discardTerminal(state domain.RunState) bool {
	return scheduler.ProvenTerminal(state) || state == domain.RunFailedReconciled || state == domain.RunAbortedAfterCrash
}

func checkWorktreeIdle(r domain.Reader, state worktreeReviewState) error {
	taskAttempt, turn := state.attempt, state.turn
	if turn.ProjectID != taskAttempt.ProjectID || turn.ChannelID != taskAttempt.ChannelID ||
		taskAttempt.Worktree.State != domain.WorktreeActive || !discardTerminal(taskAttempt.State) ||
		!discardTerminal(turn.State) || (turn.Receipt == nil && scheduler.ProvenTerminal(turn.State) && turn.State != domain.RunNotStarted) {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "工作树执行尚未确认停止，已保留"}
	}
	if state.application.State == domain.WorktreeApplicationConfirmed {
		return domain.Problem{Code: domain.PreconditionRequired, Message: "工作树还有待对账的合回，请先完成对账"}
	}
	native, err := r.NativeWorkerRecord(turn.Scope, turn.ID)
	reconciled := turn.State == domain.RunFailedReconciled || turn.State == domain.RunAbortedAfterCrash
	if err == nil && !reconciled && (turn.Receipt == nil || turn.Receipt.NativeWorker == nil ||
		!turn.Receipt.NativeWorker.Drained || turn.Receipt.NativeWorker.Lease != native.Lease) {
		return domain.Problem{Code: domain.PreconditionRequired, Message: "原生工作进程的终态尚未确认，已保留工作树"}
	}
	if err != nil && !errors.Is(err, domain.NotFound) {
		return err
	}
	claims, err := r.Claims(turn.ID)
	if err != nil {
		return err
	}
	if len(claims) != 0 {
		return domain.Problem{Code: domain.PreconditionRequired, Message: "工作树仍有执行资源锁，已保留"}
	}
	operations, err := r.Operations(turn.ID)
	if err != nil {
		return err
	}
	for _, op := range operations {
		confirmed := reconciled && op.Outcome == domain.OperationUnknown && op.ErrorCode == "changed_confirmed" && op.FinishedAt != nil
		if scheduler.PendingWrite(op.Outcome) && !confirmed {
			return domain.Problem{Code: domain.PreconditionRequired, Message: "工作树仍有未对账写入，已保留"}
		}
	}
	return nil
}

func readDiscardWorktreeState(r domain.Reader, projectID, attemptID domain.ID) (discardWorktreeState, error) {
	var out discardWorktreeState
	state, err := readWorktreeReview(r, projectID, attemptID)
	if err != nil {
		return out, err
	}
	out.worktreeReviewState = state
	if err := checkWorktreeIdle(r, state); err != nil {
		return out, err
	}
	taskAttempt, turn := state.attempt, state.turn
	out.project, err = r.Project(projectID)
	if err != nil {
		return out, err
	}
	out.task, err = r.Task(turn.Scope, taskAttempt.TaskID)
	if err != nil {
		return out, err
	}
	out.record, err = r.WorktreeDiscard(projectID, attemptID)
	if err != nil && !errors.Is(err, domain.NotFound) {
		return out, err
	}
	if !out.record.Pending {
		if err := requireActiveScope(r, turn.Scope); err != nil {
			return out, err
		}
		active, err := r.ActiveTurns()
		if err != nil {
			return out, err
		}
		target := domain.WorkspaceGrant{NodeID: out.project.NodeID, ResolvedRoot: taskAttempt.Worktree.Path}
		if state.volume != nil {
			target.ResourceKey = state.volume.ResourceKey
		} else if wtRoot, err := resolveExecutionRoot(r, out.project.NodeID, taskAttempt.Worktree.Path); err == nil {
			target.ResolvedRoot, target.ResourceKey = wtRoot.Path, wtRoot.ResourceKey
		}
		if err := rejectOverlappingClaims(r, active, []domain.WorkspaceGrant{target}); err != nil {
			return out, err
		}
	}
	return out, nil
}

func (s *Service) inspectDiscardWorktree(ctx context.Context, state discardWorktreeState) (domain.WorktreeDiscardRecord, error) {
	if state.record.Pending {
		if state.record.NodeID != string(state.project.NodeID) {
			return domain.WorktreeDiscardRecord{}, domain.PreconditionFailed
		}
		return state.record, nil
	}
	if state.application.State == domain.WorktreeApplicationApplied {
		if err := checkWorktreeRoot(state.root, state.application.ResourceKey); err != nil {
			return domain.WorktreeDiscardRecord{}, err
		}
		applied, err := workspacefs.WorktreeCommitApplied(ctx, state.root, state.application.Branch, state.application.Commit)
		if err != nil || !applied {
			return domain.WorktreeDiscardRecord{}, domain.Problem{Code: domain.PreconditionRequired, Message: "找不到已合回的版本，已保留工作树"}
		}
	}
	var inventory workspacefs.WorktreeDiscardInventory
	var err error
	if state.volume == nil {
		inventory, err = workspacefs.InspectWorktreeDiscard(ctx, state.root, s.discardWorktreesDir(), state.attempt.ID, *state.attempt.Worktree)
	} else if boundDiscardVolume(state) {
		inventory, err = workspacefs.InspectWorktreeVolumeDiscard(ctx, s.worktreeVolumesDir(), state.attempt.ID, *state.volume)
	} else {
		err = workspacefs.ErrWorktreeVolumeChanged
	}
	if err != nil {
		return domain.WorktreeDiscardRecord{}, worktreeDiscardError(err)
	}
	value := domain.WorktreeDiscardRecord{
		Target: inventory.Target, NodeID: string(state.project.NodeID),
		WorktreeDiscardPreview: domain.WorktreeDiscardPreview{
			TaskTitle: state.task.Title, Confirmation: worktreeDiscardConfirmation,
			FileCount: inventory.Count, Paths: inventory.Paths,
		},
	}
	value.Revision = hash(string(auditPayload([]string{string(state.project.ID), string(state.attempt.ID),
		string(state.turn.ChannelID), string(state.turn.ID), value.NodeID, value.TaskTitle, value.Target.Identity, value.Target.SHA256})))
	return value, nil
}

func (s *Service) discardWorktreesDir() string {
	return filepath.Join(s.cfg.DataDir, "worktrees")
}

func boundDiscardVolume(state discardWorktreeState) bool {
	record := state.volume
	return record.Source == state.root && record.WritableRoot == state.attempt.Worktree.Path &&
		record.BaseCommit == state.attempt.Worktree.BaseCommit
}

func (s *Service) WorktreeDiscardPreview(ctx context.Context, projectID, attemptID domain.ID) (domain.WorktreeDiscardPreview, error) {
	unlock := s.guardFiles("worktree:" + string(attemptID))
	defer unlock()
	state, err := view(ctx, s, func(r domain.Reader) (discardWorktreeState, error) {
		return readDiscardWorktreeState(r, projectID, attemptID)
	})
	if err != nil {
		return domain.WorktreeDiscardPreview{}, err
	}
	record, err := s.inspectDiscardWorktree(ctx, state)
	return record.WorktreeDiscardPreview, err
}

func (s *Service) DiscardWorktree(ctx context.Context, projectID, attemptID domain.ID, in domain.WorktreeDiscardInput, m domain.Mutation) (domain.Attempt, error) {
	var out domain.Attempt
	request := domain.IdempotencyRecord{Operation: "discard_worktree:" + string(attemptID),
		ActorID: domain.LocalUser, ScopeID: projectID, Key: m.Key, PayloadSHA256: m.PayloadSHA256, CreatedAt: now()}
	if !validIdempotency(request) || in.Confirmation != worktreeDiscardConfirmation || len(in.Revision) != 64 {
		return out, domain.Invalid
	}
	if _, err := hex.DecodeString(in.Revision); err != nil {
		return out, domain.Invalid
	}
	unlock := s.guardFiles("worktree:" + string(attemptID))
	defer unlock()
	s.workspaceAdmission.Lock()
	defer s.workspaceAdmission.Unlock()
	prior, err := view(ctx, s, func(r domain.Reader) (*domain.IdempotencyRecord, error) { return r.Idempotency(request) })
	if err != nil {
		return out, err
	}
	if prior != nil && len(prior.Result) != 0 {
		err := json.Unmarshal(prior.Result, &out)
		return out, err
	}
	state, err := view(ctx, s, func(r domain.Reader) (discardWorktreeState, error) {
		return readDiscardWorktreeState(r, projectID, attemptID)
	})
	if err != nil {
		return out, err
	}
	record, err := s.inspectDiscardWorktree(ctx, state)
	if err != nil {
		return out, err
	}
	if record.Revision != in.Revision || record.Confirmation != in.Confirmation {
		return out, worktreeDiscardError(workspacefs.ErrWorktreeDiscardChanged)
	}
	if err := s.update(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
		if _, err := tx.ReserveIdempotency(request); err != nil {
			return err
		}
		if !record.Pending {
			record.Pending = true
			return insertWorktreeDiscardRecord(tx, state, record)
		}
		return nil
	}); err != nil {
		return out, err
	}
	if err := s.discardWorktreeFiles(ctx, state, &record); err != nil {
		if errors.Is(err, workspacefs.ErrWorktreeDiscardChanged) && !record.Ready {
			record.Pending = false
			if saveErr := s.update(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
				return insertWorktreeDiscardRecord(tx, state, record)
			}); saveErr != nil {
				return out, saveErr
			}
		}
		return out, worktreeDiscardError(err)
	}
	if err := dropWorktreeApplication(ctx, state.worktreeReviewState, state.application); err != nil {
		return out, worktreeDiscardError(errors.Join(workspacefs.ErrWorktreeDiscardPending, err))
	}
	out = state.attempt
	out.Worktree.State, out.UpdatedAt = domain.WorktreeReleased, now()
	request.Result = auditPayload(out)
	record.Pending = false
	err = s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		if err := tx.SaveAttempt(out); err != nil {
			return err
		}
		if err := insertWorktreeDiscardRecord(tx, state, record); err != nil {
			return err
		}
		emit(events, domain.EventTask, state.turn.Scope, state.attempt.TaskID)
		return tx.CompleteIdempotency(request)
	})
	return out, err
}

func (s *Service) discardWorktreeFiles(ctx context.Context, state discardWorktreeState, record *domain.WorktreeDiscardRecord) error {
	attempt := state.attempt
	if state.volume != nil {
		if !boundDiscardVolume(state) {
			return workspacefs.ErrWorktreeVolumeChanged
		}
		return workspacefs.DiscardWorktreeVolume(ctx, s.worktreeVolumesDir(), attempt.ID, *state.volume, record.Target)
	}
	if !record.Ready {
		if err := workspacefs.PrepareWorktreeDiscard(ctx, state.root, s.discardWorktreesDir(), attempt.ID, *attempt.Worktree, record.Target); err != nil {
			return err
		}
		record.Ready = true
		if err := s.update(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
			return insertWorktreeDiscardRecord(tx, state, *record)
		}); err != nil {
			return err
		}
	}
	return workspacefs.FinishWorktreeDiscard(ctx, state.root, s.discardWorktreesDir(), attempt.ID, *attempt.Worktree, record.Target)
}

func insertWorktreeDiscardRecord(tx domain.Transaction, state discardWorktreeState, record domain.WorktreeDiscardRecord) error {
	return tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: state.turn.Scope, ActorID: domain.LocalUser,
		Type: "worktree_discard", EntityType: "worktree", EntityID: state.attempt.ID, Payload: auditPayload(record), CreatedAt: now()})
}

func requireNoPendingWorktreeDiscard(r domain.Reader, projectID, attemptID domain.ID) error {
	record, err := r.WorktreeDiscard(projectID, attemptID)
	if errors.Is(err, domain.NotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if record.Pending {
		return worktreeDiscardError(workspacefs.ErrWorktreeDiscardPending)
	}
	return nil
}

func worktreeDiscardError(err error) error {
	switch {
	case errors.Is(err, workspacefs.ErrWorktreeDiscardChanged):
		return domain.Problem{Code: domain.Conflict, Message: workspacefs.ErrWorktreeDiscardChanged.Error()}
	case errors.Is(err, workspacefs.ErrWorktreeDiscardPending):
		return domain.Problem{Code: domain.PreconditionRequired, Message: workspacefs.ErrWorktreeDiscardPending.Error()}
	case errors.Is(err, workspacefs.ErrWorktreeDiscardMount):
		return domain.Problem{Code: domain.PreconditionFailed, Message: workspacefs.ErrWorktreeDiscardMount.Error()}
	default:
		return worktreeReviewError(err)
	}
}
