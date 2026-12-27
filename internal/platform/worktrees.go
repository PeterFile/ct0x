package platform

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/scheduler"
	"agentworkspace/internal/workspacefs"
)

func (s *Service) ReleaseWorktree(ctx context.Context, projectID, attemptID domain.ID, m domain.Mutation) (domain.Attempt, error) {
	var attempt domain.Attempt
	if m.Key == "" || len(m.PayloadSHA256) != 64 {
		return attempt, domain.Invalid
	}
	unlock := s.guardWorktreeMutation(attemptID)
	defer unlock()
	op := "release_worktree:" + string(attemptID)
	prior, err := view(ctx, s, func(r domain.Reader) (*domain.IdempotencyRecord, error) {
		return r.Idempotency(domain.IdempotencyRecord{Operation: op, ActorID: domain.LocalUser, ScopeID: projectID,
			Key: m.Key, PayloadSHA256: m.PayloadSHA256})
	})
	if err != nil {
		return attempt, err
	}
	if prior != nil {
		err := json.Unmarshal(prior.Result, &attempt)
		return attempt, err
	}
	state, err := view(ctx, s, func(r domain.Reader) (worktreeReviewState, error) {
		state, err := readWorktreeReview(r, projectID, attemptID)
		if err != nil {
			return state, err
		}
		if err := requireActiveScope(r, state.turn.Scope); err != nil {
			return state, err
		}
		if scheduler.Active(state.attempt.State) {
			return state, domain.PreconditionFailed
		}
		return state, requireNoPendingWorktreeDiscard(r, projectID, attemptID)
	})
	if err != nil {
		return attempt, err
	}
	attempt = state.attempt
	source, application, volume := state.root, state.application, state.volume
	if attempt.Worktree.State == domain.WorktreeActive {
		release, err := s.guardWorktreeRoots(ctx, source, attempt.Worktree.Path)
		if err != nil {
			return attempt, err
		}
		defer release()
		if err := state.checkSyncRoot(ctx, true); err != nil {
			return attempt, err
		}
		dir := filepath.Join(s.cfg.DataDir, "worktrees")
		switch {
		case application.State == domain.WorktreeApplicationApplied:
			if err := checkWorktreeRoot(source, application.ResourceKey); err != nil {
				return attempt, err
			}
			applied, checkErr := workspacefs.WorktreeCommitApplied(ctx, source, application.Branch, application.Commit)
			if checkErr != nil {
				return attempt, worktreeReviewError(checkErr)
			}
			if !applied {
				return attempt, domain.Problem{Code: domain.Conflict, Message: "目标分支中找不到已合回的版本，工作树已保留"}
			}
			if volume == nil && application.Merge != nil {
				err = workspacefs.ReleaseThreeWayWorktree(ctx, source, dir, attemptID, *attempt.Worktree, application)
			} else if volume == nil {
				err = workspacefs.ReleaseAppliedWorktree(ctx, source, dir, attemptID, *attempt.Worktree, application.Commit)
			} else {
				err = s.releaseVolumeWorktree(ctx, attempt, source, *volume, application)
			}
		case application.State == domain.WorktreeApplicationConfirmed:
			return attempt, domain.Problem{Code: domain.Conflict, Message: "工作树已有待完成的合回，请先完成对账"}
		default:
			if volume != nil {
				err = s.releaseVolumeWorktree(ctx, attempt, source, *volume, application)
				break
			}
			if application.State == domain.WorktreeApplicationUnapplied {
				if err := dropWorktreeApplication(ctx, state, application); err != nil {
					return attempt, worktreeReviewError(err)
				}
			}
			err = workspacefs.ReleaseWorktree(ctx, source, dir, attemptID, *attempt.Worktree)
		}
		if err != nil {
			switch {
			case errors.Is(err, workspacefs.ErrWorktreeFilters):
				return attempt, worktreeReviewError(err)
			case errors.Is(err, workspacefs.ErrWorktreeDirty):
				return attempt, domain.Problem{Code: domain.Conflict, Message: workspacefs.ErrWorktreeDirty.Error()}
			case errors.Is(err, workspacefs.ErrRootChanged):
				return attempt, domain.Problem{Code: domain.PreconditionFailed, Message: "工作树路径或 Git 登记已变化，记录已保留"}
			default:
				return attempt, worktreeReviewError(err)
			}
		}
	}
	return mutate(ctx, s, op, domain.LocalUser, projectID, m, func(tx domain.Transaction, events *[]domain.Event) (domain.Attempt, error) {
		if attempt.Worktree.State == domain.WorktreeReleased {
			return tx.Attempt(projectID, attempt.ID)
		}
		attempt, err := markTreeReleased(tx, state)
		if err != nil {
			return attempt, err
		}
		emit(events, domain.EventTask, domain.Scope{ProjectID: projectID, ChannelID: attempt.ChannelID}, attempt.TaskID)
		return attempt, nil
	})
}

func markTreeReleased(tx domain.Transaction, state worktreeReviewState) (domain.Attempt, error) {
	a := state.attempt
	if state.synced != nil {
		if err := tx.ReleaseWorktreeSync(a.ProjectID, state.treeID); err != nil {
			return domain.Attempt{}, err
		}
		return tx.Attempt(a.ProjectID, a.ID)
	}
	if state.repository != nil {
		if err := tx.ReleaseRepositoryWorktree(a, state.treeID); err != nil {
			return domain.Attempt{}, err
		}
	}
	if state.treeID == a.ID {
		a.Worktree.State, a.UpdatedAt = domain.WorktreeReleased, now()
		if err := tx.SaveAttempt(a); err != nil {
			return domain.Attempt{}, err
		}
	}
	return tx.Attempt(a.ProjectID, a.ID)
}
