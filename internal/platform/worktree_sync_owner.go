package platform

import (
	"context"
	"errors"
	"os"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

func selectWorktree(r domain.Reader, project, tree domain.ID) (worktreeReviewState, error) {
	state := worktreeReviewState{treeID: tree, repositoryID: project}
	a, err := r.Attempt(project, tree)
	if errors.Is(err, domain.NotFound) {
		record, err := r.WorktreeSync(project, tree)
		if err != nil {
			return state, err
		}
		a, err = r.Attempt(project, record.AttemptID)
		if err != nil {
			return state, err
		}
		if a.Worktree == nil || record.OriginalTreeID != a.ID || record.ChannelID != a.ChannelID || record.TaskID != a.TaskID ||
			record.TaskRevision != a.TaskRevision || record.RepositoryID != project {
			return state, syncWorktreeUnavailable
		}
		state.original = a.Worktree
		a.Worktree = &record.Worktree
		state.synced = &record
	} else if err != nil {
		return state, err
	}
	if latest := currentSync(a, state.repositoryID); state.synced == nil && latest != nil {
		record, err := r.WorktreeSync(project, latest.TreeID)
		if err != nil {
			return state, err
		}
		if record.OriginalTreeID != tree || record.AttemptID != a.ID {
			return state, syncWorktreeUnavailable
		}
		state.originalKey = record.OriginalKey
	}
	state.attempt = a
	return state, nil
}

func (state worktreeReviewState) current() bool {
	if state.synced != nil {
		return state.synced.Status == domain.WorktreeSyncCurrent
	}
	return currentSync(state.attempt, state.repositoryID) == nil
}

func (state worktreeReviewState) checkSyncRoot(ctx context.Context, allowMissing bool) error {
	expected := state.originalKey
	if record := state.synced; record != nil {
		if err := checkWorktreeRoot(state.root, record.SourceKey); err != nil {
			return err
		}
		key, err := workspacefs.WorktreeMergeRepository(ctx, state.root)
		if err != nil || key != record.Merge.Repository {
			return syncWorktreeUnavailable
		}
		expected = record.RootKey
	} else if expected == "" {
		return nil
	}
	path := state.attempt.Worktree.Path
	if allowMissing {
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			return nil
		}
	}
	if expected == "" || checkWorktreeRoot(path, expected) != nil {
		return syncWorktreeUnavailable
	}
	return nil
}

func releaseSelectedWorktree(tx domain.Transaction, a domain.Attempt, treeID domain.ID) (domain.Attempt, error) {
	if a.ID != treeID {
		if err := tx.ReleaseWorktreeSync(a.ProjectID, treeID); err != nil {
			return domain.Attempt{}, err
		}
	} else {
		a.Worktree.State, a.UpdatedAt = domain.WorktreeReleased, now()
		if err := tx.SaveAttempt(a); err != nil {
			return domain.Attempt{}, err
		}
	}
	return tx.Attempt(a.ProjectID, a.ID)
}
