package workspacefs

import (
	"errors"

	"agentworkspace/internal/domain"
)

func (merged WorktreeMergeDiff) Sync(parent string, id domain.ID, expected domain.Worktree, key string, bind func(string) error) (WorktreePreview, error) {
	var empty WorktreePreview
	ctx, source := merged.ctx, merged.repository.source
	if err := merged.checkClean(); err != nil {
		return empty, err
	}
	_, path, err := reviewWorktreePath(ctx, source, parent, id, expected)
	if err != nil || expected.BaseCommit != merged.result.Target {
		return empty, errors.Join(ErrWorktreeReviewChanged, err)
	}
	if key == "" {
		if exists, err := worktreeRegistered(ctx, source, path); err != nil || exists || bind == nil {
			return empty, errors.Join(ErrRootChanged, err)
		}
		prior, err := merged.diff.Continuation(parent, merged.branch)
		if err != nil {
			return empty, err
		}
		defer prior.Close()
		_, err = createWorktreeFrom(ctx, source, parent, id, expected.BaseCommit, prior, func(created string) error {
			actual, resourceKey, _, err := ResolveRoot(created)
			if err != nil || actual != path || created != path {
				return errors.Join(ErrRootChanged, err)
			}
			key = resourceKey
			if err := bind(key); err != nil {
				return err
			}
			return sameDiscardRoot(path, key)
		})
		if err != nil {
			return empty, err
		}
	}
	if err := sameDiscardRoot(path, key); err != nil {
		return empty, err
	}
	preview, err := PreviewWorktree(ctx, source, parent, id, expected)
	if err != nil || preview.Branch != merged.branch || preview.Tree != merged.result.Tree {
		return empty, errors.Join(ErrWorktreeReviewChanged, err)
	}
	if matches, err := worktreeIndexMatches(ctx, path, expected.BaseCommit); err != nil || !matches {
		return empty, errors.Join(ErrWorktreeDirty, err)
	}
	if ignored, err := git(ctx, path, "ls-files", "--others", "--ignored", "--exclude-standard", "-z"); err != nil || ignored != "" {
		return empty, errors.Join(ErrWorktreeDirty, err)
	}
	if err := sameDiscardRoot(path, key); err != nil {
		return empty, err
	}
	if err := merged.checkClean(); err != nil {
		return empty, err
	}
	return preview, nil
}
