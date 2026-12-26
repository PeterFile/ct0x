package workspacefs

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"agentworkspace/internal/domain"
)

func CheckRepositorySetupTree(ctx context.Context, repo domain.ProjectRepository, privateParent string, id domain.ID, tree domain.Worktree, key string, prior *WorktreeContinuation) error {
	if err := checkSetupTree(ctx, repo, privateParent, id, tree, key, prior); err != nil {
		return err
	}
	if err := checkWorktreeFilters(ctx, tree.Path); err != nil {
		return err
	}
	if err := checkWorktreeIndex(ctx, tree.Path); err != nil {
		return err
	}
	status, err := git(ctx, tree.Path, "status", "--porcelain=v1", "--untracked-files=all", "--ignored", "--ignore-submodules=none")
	if err != nil || status != "" {
		return ErrWorktreeDirty
	}
	return nil
}

func (prior *WorktreeContinuation) RestoreAfterSetup(ctx context.Context, repo domain.ProjectRepository, privateParent string, id domain.ID, tree domain.Worktree, key string) error {
	if err := checkSetupTree(ctx, repo, privateParent, id, tree, key, prior); err != nil {
		return err
	}
	stage, _, err := worktreeSnapshot(ctx, tree.Path, tree.BaseCommit)
	if err != nil {
		return err
	}
	defer stage.close()
	if err := prior.unpack(tree.BaseCommit, func(args ...string) *exec.Cmd { return stage.command(ctx, args...) }); err != nil {
		return err
	}
	if _, err := stage.git(ctx, "read-tree", "--reset", "-u", prior.tree); err != nil {
		return err
	}
	restored, err := stage.capture(ctx, tree.BaseCommit)
	if err != nil || restored != prior.tree {
		return ErrWorktreeReviewChanged
	}
	return checkSetupTree(ctx, repo, privateParent, id, tree, key, prior)
}

func checkSetupTree(ctx context.Context, repo domain.ProjectRepository, privateParent string, id domain.ID, tree domain.Worktree, key string, prior *WorktreeContinuation) error {
	source, path, err := reviewWorktreePath(ctx, repo.RootPath, privateParent, id, tree)
	if err != nil {
		return err
	}
	root, actual, err := openNativeGitRoot(path)
	if err != nil {
		return err
	}
	defer root.Close()
	if key != actual || key == repo.ResourceKey {
		return ErrRootChanged
	}
	common, err := ProjectGitCommon(path)
	if err != nil || common != repo.GitCommonPath {
		return ErrRootChanged
	}
	if err := checkWorktree(ctx, source, path, tree.BaseCommit); err != nil {
		return err
	}
	if prior != nil {
		if err := prior.checkSource(ctx, source, tree.BaseCommit); err != nil {
			return err
		}
	}
	before, err := root.Stat(".")
	if err != nil {
		return err
	}
	mount, err := worktreeDiscardMount(path, before)
	if err != nil {
		return err
	}
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		info, err := root.Lstat(name)
		if err != nil {
			return err
		}
		current, err := worktreeDiscardMount(filepath.Join(path, name), info)
		if err != nil || current != mount {
			return ErrWorktreeDiscardMount
		}
		if !info.IsDir() && (info.Sys().(*syscall.Stat_t).Nlink != 1 || !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0) {
			return ErrWorktreeDirty
		}
		return nil
	})
	if err != nil {
		return err
	}
	after, err := os.Lstat(path)
	if err != nil || !sameFileState(before, after) {
		return ErrRootChanged
	}
	return nil
}
