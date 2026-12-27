package platform

import (
	"context"
	"errors"
	"os"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

type repositorySync struct {
	current *domain.WorktreeSync
	pending bool
}

func activePendingSync(x domain.WorktreeSync) bool {
	return x.Status == domain.WorktreeSyncPending && x.Worktree.State == domain.WorktreeActive
}

func syncForRepository(a domain.Attempt, repository domain.ID) (sync repositorySync) {
	for i := range a.WorktreeSyncs {
		x := &a.WorktreeSyncs[i]
		if x.RepositoryID != repository {
			continue
		}
		if x.Status == domain.WorktreeSyncCurrent {
			sync.current = x
		} else if activePendingSync(*x) {
			sync.pending = true
		}
	}
	return sync
}

func (sync repositorySync) tree(id domain.ID, original *domain.Worktree) (domain.ID, *domain.Worktree) {
	if sync.pending {
		return "", nil
	}
	if sync.current != nil {
		return sync.current.TreeID, &sync.current.Worktree
	}
	return id, original
}

func (state worktreeReviewState) latestSealed() bool {
	if state.synced != nil {
		return state.synced.Status == domain.WorktreeSyncCurrent
	}
	return state.syncs.current == nil
}

func (state worktreeReviewState) current() bool {
	return !state.syncs.pending && state.latestSealed()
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
