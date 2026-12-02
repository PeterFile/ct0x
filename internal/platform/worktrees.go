package platform

import (
	"context"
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
	unlock := s.guardFiles("worktree:" + string(attemptID))
	defer unlock()
	var source string
	err := s.db.View(ctx, func(r domain.Reader) error {
		var err error
		attempt, err = r.Attempt(projectID, attemptID)
		if err != nil {
			return err
		}
		if attempt.Worktree == nil || scheduler.Active(attempt.State) {
			return domain.PreconditionFailed
		}
		p, err := r.Project(projectID)
		source = p.RootPath
		return err
	})
	if err != nil {
		return attempt, err
	}
	if attempt.Worktree.State == domain.WorktreeActive {
		if err := workspacefs.ReleaseWorktree(ctx, source, filepath.Join(s.cfg.DataDir, "worktrees"), attemptID, *attempt.Worktree); err != nil {
			switch {
			case errors.Is(err, workspacefs.ErrWorktreeDirty):
				return attempt, domain.Problem{Code: domain.Conflict, Message: workspacefs.ErrWorktreeDirty.Error()}
			case errors.Is(err, workspacefs.ErrRootChanged):
				return attempt, domain.Problem{Code: domain.PreconditionFailed, Message: "工作树路径或 Git 登记已变化，记录已保留"}
			default:
				return attempt, err
			}
		}
	}
	return mutate(ctx, s, "release_worktree:"+string(attemptID), domain.LocalUser, projectID, m, func(tx domain.Transaction, events *[]domain.Event) (domain.Attempt, error) {
		if attempt.Worktree.State == domain.WorktreeReleased {
			return attempt, nil
		}
		attempt.Worktree.State, attempt.UpdatedAt = domain.WorktreeReleased, now()
		if err := tx.SaveAttempt(attempt); err != nil {
			return attempt, err
		}
		emit(events, domain.EventTask, domain.Scope{ProjectID: projectID, ChannelID: attempt.ChannelID}, attempt.TaskID)
		return attempt, nil
	})
}
