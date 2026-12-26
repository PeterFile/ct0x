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
	var selected worktreeReviewState
	var source string
	var application domain.WorktreeApplication
	var volume *domain.WorktreeVolumeRecord
	err = s.read(ctx, func(r domain.Reader) error {
		var err error
		selected, err = selectWorktree(r, projectID, attemptID)
		attempt = selected.attempt
		if err != nil {
			return err
		}
		if err := requireActiveScope(r, domain.Scope{ProjectID: projectID, ChannelID: attempt.ChannelID}); err != nil {
			return err
		}
		if attempt.Worktree == nil || scheduler.Active(attempt.State) {
			return domain.PreconditionFailed
		}
		if err := requireNoPendingWorktreeDiscard(r, projectID, attemptID); err != nil {
			return err
		}
		p, err := r.Project(projectID)
		if err != nil {
			return err
		}
		if attempt.Worktree.State == domain.WorktreeActive {
			root, err := checkedProjectRoot(r, domain.ProjectRoot{NodeID: p.NodeID, ResolvedRoot: p.RootPath, ResourceKey: p.RootResourceKey})
			if err != nil {
				return err
			}
			source = root.LocalPath
		}
		turn := domain.Turn{ID: attempt.TurnID, Scope: domain.Scope{ProjectID: projectID, ChannelID: attempt.ChannelID}}
		volume, err = readWorktreeVolume(r, turn, attempt.ID)
		if err != nil {
			return err
		}
		application, err = r.WorktreeApplication(projectID, attemptID)
		if errors.Is(err, domain.NotFound) {
			err = nil
		}
		return err
	})
	if err != nil {
		return attempt, err
	}
	if attempt.Worktree.State == domain.WorktreeActive {
		release, err := s.guardWorktreeRoots(ctx, source, attempt.Worktree.Path)
		if err != nil {
			return attempt, err
		}
		defer release()
		selected.root = source
		if err := selected.checkSyncRoot(ctx, true); err != nil {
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
				state := selected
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
		owner, err := releaseSelectedWorktree(tx, attempt, attemptID)
		if err != nil {
			return attempt, err
		}
		emit(events, domain.EventTask, domain.Scope{ProjectID: projectID, ChannelID: attempt.ChannelID}, attempt.TaskID)
		return owner, nil
	})
}
