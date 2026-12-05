//go:build unix

package workspacefs

import (
	"context"
	"encoding/hex"
	"errors"
	"os"

	"agentworkspace/internal/domain"
)

func mergeWorktreeRef(attemptID domain.ID, version string) (string, error) {
	if !worktreeID.MatchString(string(attemptID)) || len(version) != 64 {
		return "", ErrPath
	}
	if _, err := hex.DecodeString(version); err != nil {
		return "", ErrPath
	}
	return "refs/agent-workspace/worktree-merge/" + string(attemptID) + "/" + version, nil
}

func FindPreparedThreeWayWorktreeCommit(ctx context.Context, source string, attemptID domain.ID, application domain.WorktreeApplication) (string, error) {
	ref, err := mergeWorktreeRef(attemptID, application.Merge.Version)
	if err != nil {
		return "", err
	}
	source, err = exactWorktreeRoot(ctx, source)
	if err != nil {
		return "", err
	}
	return findPreparedWorktreeCommit(ctx, source, ref, application.ApplyBase(), application.ApplyTree())
}

func PrepareThreeWayWorktreeCommit(ctx context.Context, source string, attemptID domain.ID, application domain.WorktreeApplication, promote func() error) (string, error) {
	ref, err := mergeWorktreeRef(attemptID, application.Merge.Version)
	if err != nil {
		return "", err
	}
	repository, err := WorktreeMergeRepository(ctx, source)
	if err != nil || repository != application.Merge.Repository {
		return "", errors.Join(ErrWorktreeReviewChanged, err)
	}
	return prepareWorktreeCommitAtRef(ctx, source, ref, application, promote)
}

func ApplyThreeWayWorktreeCommit(ctx context.Context, source string, application domain.WorktreeApplication) error {
	source, err := exactWorktreeRoot(ctx, source)
	if err != nil {
		return err
	}
	tree, err := preparedWorktreeTree(ctx, source, application.ApplyBase(), application.Commit)
	if err != nil || tree != application.ApplyTree() {
		return errors.Join(ErrWorktreeReviewChanged, err)
	}
	return applyWorktreeTransaction(ctx, source, application.Branch, application.ApplyBase(), application.Commit,
		tree, application.Merge.Repository)
}

func DropPreparedThreeWayWorktreeCommit(ctx context.Context, source string, attemptID domain.ID, application domain.WorktreeApplication) error {
	ref, err := mergeWorktreeRef(attemptID, application.Merge.Version)
	if err != nil {
		return err
	}
	source, err = exactWorktreeRoot(ctx, source)
	if err != nil {
		return err
	}
	return dropWorktreeRef(ctx, source, ref, application.Commit)
}

func ReleaseThreeWayWorktree(ctx context.Context, source, privateParent string, attemptID domain.ID, worktree domain.Worktree, application domain.WorktreeApplication) error {
	source, path, err := reviewWorktreePath(ctx, source, privateParent, attemptID, worktree)
	if err != nil {
		return err
	}
	tree, err := preparedWorktreeTree(ctx, source, application.ApplyBase(), application.Commit)
	if err != nil || tree != application.ApplyTree() || worktree.BaseCommit != application.BaseCommit {
		return errors.Join(ErrWorktreeReviewChanged, err)
	}
	mergeRef, err := mergeWorktreeRef(attemptID, application.Merge.Version)
	if err != nil {
		return err
	}
	releaseRef := mergeRef + "-release"
	commit, err := findPreparedWorktreeCommit(ctx, source, releaseRef, application.BaseCommit, application.Tree)
	if err != nil {
		return err
	}
	if commit == "" {
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			registered, err := worktreeRegistered(ctx, source, path)
			if err != nil || registered {
				return errors.Join(ErrWorktreeDirty, err)
			}
			return dropWorktreeRef(ctx, source, mergeRef, application.Commit)
		} else if err != nil {
			return err
		}
		commit, err = prepareMergedWorktreeRelease(ctx, source, path, releaseRef, application)
		if err != nil {
			return err
		}
	}
	if err := releaseAppliedWorktreeTree(ctx, source, privateParent, attemptID, worktree, path, application.Tree, commit, releaseRef); err != nil {
		return err
	}
	return dropWorktreeRef(ctx, source, mergeRef, application.Commit)
}

func prepareMergedWorktreeRelease(ctx context.Context, source, path, ref string, application domain.WorktreeApplication) (string, error) {
	if err := checkWorktree(ctx, source, path, application.BaseCommit); err != nil {
		return "", err
	}
	snapshot, tree, err := worktreeSnapshot(ctx, path, application.BaseCommit)
	if err != nil {
		return "", err
	}
	defer snapshot.close()
	if tree != application.Tree {
		return "", ErrWorktreeDirty
	}
	if err := snapshot.promote(ctx, tree); err != nil {
		return "", err
	}
	commit, err := createReviewedWorktreeCommit(ctx, source, tree, application.BaseCommit, application.CommitInfo)
	if err != nil {
		return "", err
	}
	_, err = git(ctx, source, "update-ref", "--no-deref", ref, commit, "")
	return commit, err
}
