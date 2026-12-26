package platform

import (
	"context"
	"errors"
	"os"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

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
