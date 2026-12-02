//go:build unix

package workspacefs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"agentworkspace/internal/domain"
)

var (
	ErrWorktreeDirty = errors.New("工作树含有变更或新提交，已保留")
	worktreeID       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)
	commitID         = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
)

func CreateWorktree(ctx context.Context, source, privateParent string, attemptID domain.ID, baseCommit string) (domain.Worktree, error) {
	source, path, err := worktreePath(ctx, source, privateParent, attemptID)
	if err != nil {
		return domain.Worktree{}, err
	}
	if baseCommit == "" {
		baseCommit = "HEAD"
	} else if !commitID.MatchString(baseCommit) {
		return domain.Worktree{}, errors.New("工作树基版本必须是完整的提交哈希")
	}
	base, err := git(ctx, source, "rev-parse", "--verify", baseCommit+"^{commit}")
	if err != nil {
		return domain.Worktree{}, err
	}
	base = strings.TrimSpace(base)
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		if _, err := git(ctx, source, "worktree", "add", "--detach", "--", path, base); err != nil {
			return domain.Worktree{}, err
		}
	} else if err != nil {
		return domain.Worktree{}, err
	}
	if err := checkWorktree(ctx, source, path, base); err != nil {
		return domain.Worktree{}, err
	}
	return domain.Worktree{Path: path, BaseCommit: base, State: domain.WorktreeActive}, nil
}

func ReleaseWorktree(ctx context.Context, source, privateParent string, attemptID domain.ID, worktree domain.Worktree) error {
	source, path, err := worktreePath(ctx, source, privateParent, attemptID)
	if err != nil {
		return err
	}
	if path != worktree.Path || !commitID.MatchString(worktree.BaseCommit) {
		return ErrPath
	}
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		registered, err := worktreeRegistered(ctx, source, path)
		if err != nil {
			return err
		}
		if registered {
			return ErrRootChanged
		}
		return nil
	} else if err != nil {
		return err
	}
	if err := checkWorktree(ctx, source, path, worktree.BaseCommit); err != nil {
		return err
	}
	status, err := git(ctx, path, "status", "--porcelain=v1", "--untracked-files=all", "--ignored", "--ignore-submodules=none")
	if err != nil {
		return err
	}
	if status != "" {
		return ErrWorktreeDirty
	}
	_, err = git(ctx, source, "worktree", "remove", "--", path)
	return err
}

func worktreePath(ctx context.Context, source, privateParent string, attemptID domain.ID) (string, string, error) {
	if !worktreeID.MatchString(string(attemptID)) {
		return "", "", ErrPath
	}
	source, _, _, err := ResolveRoot(source)
	if err != nil {
		return "", "", err
	}
	top, err := git(ctx, source, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", "", err
	}
	source = strings.TrimSuffix(top, "\n")
	parent, _, info, err := ResolveRoot(privateParent)
	if err != nil {
		return "", "", err
	}
	if !privateStageDir(info) {
		return "", "", errors.New("工作树父目录必须为平台私有")
	}
	path := filepath.Join(parent, string(attemptID))
	for _, pair := range [][2]string{{source, path}, {path, source}} {
		relative, err := filepath.Rel(pair[0], pair[1])
		if err != nil || filepath.IsLocal(relative) {
			return "", "", ErrPath
		}
	}
	return source, path, nil
}

func checkWorktree(ctx context.Context, source, path, base string) error {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() {
		return errors.Join(ErrRootChanged, err)
	}
	marker, err := os.Lstat(filepath.Join(path, ".git"))
	if err != nil || !marker.Mode().IsRegular() {
		return errors.Join(ErrRootChanged, err)
	}
	registered, err := worktreeRegistered(ctx, source, path)
	if err != nil {
		return err
	}
	if !registered {
		return ErrRootChanged
	}
	common, err := git(ctx, source, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return err
	}
	details, err := git(ctx, path, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir", "HEAD", "--abbrev-ref", "HEAD")
	if err != nil {
		return err
	}
	fields := strings.Split(strings.TrimSuffix(details, "\n"), "\n")
	if len(fields) != 4 || fields[0] != path || fields[1] != strings.TrimSuffix(common, "\n") {
		return ErrRootChanged
	}
	if fields[2] != base || fields[3] != "HEAD" {
		return ErrWorktreeDirty
	}
	return nil
}

func worktreeRegistered(ctx context.Context, source, path string) (bool, error) {
	registered, err := git(ctx, source, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return false, err
	}
	for item := range strings.SplitSeq(registered, "\x00") {
		if item == "worktree "+path {
			return true, nil
		}
	}
	return false, nil
}

func git(ctx context.Context, path string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", path, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}, args...)...)
	for _, env := range os.Environ() {
		if !strings.HasPrefix(env, "GIT_") {
			cmd.Env = append(cmd.Env, env)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0")
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", fmt.Errorf("Git 工作树操作失败：%s：%w", strings.TrimSpace(string(exit.Stderr)), err)
		}
		return "", fmt.Errorf("Git 工作树操作失败：%w", err)
	}
	return string(out), nil
}
