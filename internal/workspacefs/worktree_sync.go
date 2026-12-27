package workspacefs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"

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
		_, err = createWorktreeFrom(ctx, source, parent, id, expected.BaseCommit, prior, false, func(created string) error {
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

type syncInputPaths map[string]map[string]os.FileInfo

func (paths syncInputPaths) add(dir string, names ...string) {
	if paths[dir] == nil {
		paths[dir] = make(map[string]os.FileInfo)
	}
	for _, name := range names {
		paths[dir][name] = nil
	}
}

func (paths syncInputPaths) inspect(capture bool) error {
	for dir, files := range paths {
		root, err := os.OpenRoot(dir)
		if err != nil {
			return errors.Join(ErrWorktreeReviewChanged, err)
		}
		defer root.Close()
		for name, before := range files {
			after, err := root.Lstat(name)
			if err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
				return errors.Join(ErrWorktreeReviewChanged, err)
			}
			if capture {
				files[name] = after
			} else if (before == nil) != (after == nil) || before != nil && !sameFileState(before, after) {
				return ErrWorktreeReviewChanged
			}
		}
	}
	return nil
}

type syncFileList struct {
	paths   syncInputPaths
	roots   []string
	partial string
}

func (list *syncFileList) Write(data []byte) (int, error) {
	for input := string(data); input != ""; {
		path, rest, complete := strings.Cut(input, "\x00")
		if len(list.partial)+len(path) > 1024*1024 {
			return 0, ErrWorktreeGitOutput
		}
		path = list.partial + path
		if !complete {
			list.partial = path
			break
		}
		if !filepath.IsLocal(path) {
			return 0, ErrPath
		}
		for _, root := range list.roots {
			list.paths.add(root, ".", path, filepath.Dir(path))
		}
		list.partial, input = "", rest
	}
	return len(data), nil
}

func (merged WorktreeMergeDiff) SyncInputs(taskID domain.ID, previous, candidate string) (func() error, error) {
	paths := syncInputPaths{}
	paths.add(merged.repository.source, ".git")
	pin := publicationRef(domain.WorktreePublication{TaskID: taskID, Head: merged.result.Target})
	paths.add(filepath.Dir(merged.repository.index), "HEAD", "index")
	paths.add(filepath.Dir(merged.repository.objects), merged.branch, pin, "packed-refs", "reftable/tables.list", "config")
	for _, dir := range []string{previous, candidate} {
		gitDir, _, err := worktreeMergeGitDirectory(merged.ctx, dir, "--absolute-git-dir")
		if err != nil {
			return nil, err
		}
		paths.add(gitDir, "HEAD", "index")
		paths.add(dir, ".git")
	}
	roots := []string{merged.repository.source, previous, candidate}
	for _, dir := range roots {
		args := []string{"ls-files", "--cached", "-z"}
		if dir != merged.repository.source {
			args = append(args, "--others", "--exclude-standard")
		}
		list := syncFileList{roots: roots, paths: paths}
		if err := gitWithOutput(merged.ctx, dir, "", &list, args...); err != nil {
			return nil, err
		}
		if list.partial != "" {
			return nil, ErrWorktreeGitOutput
		}
	}
	if err := paths.inspect(true); err != nil {
		return nil, err
	}
	return func() error { return paths.inspect(false) }, nil
}
