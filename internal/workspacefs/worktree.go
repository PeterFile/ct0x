//go:build unix

package workspacefs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"agentworkspace/internal/domain"
)

var (
	ErrWorktreeDirty       = errors.New("工作树含有变更或新提交，已保留")
	ErrWorktreeUnavailable = errors.New("请使用 Git 工作树的根目录作为项目目录")
	worktreeID             = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)
	commitID               = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
)

func ResolveWorktreeBase(ctx context.Context, source string) (string, error) {
	source, err := exactWorktreeRoot(ctx, source)
	if err != nil {
		return "", err
	}
	base, err := git(ctx, source, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return "", err
	}
	base = strings.TrimSuffix(base, "\n")
	if !commitID.MatchString(base) {
		return "", ErrRootChanged
	}
	return base, nil
}

func CreateWorktree(ctx context.Context, source, privateParent string, attemptID domain.ID, baseCommit string) (domain.Worktree, error) {
	return CreateWorktreeFrom(ctx, source, privateParent, attemptID, baseCommit, nil)
}

func CreateWorktreeFrom(ctx context.Context, source, privateParent string, attemptID domain.ID, baseCommit string, prior *WorktreeContinuation) (domain.Worktree, error) {
	return createWorktreeFrom(ctx, source, privateParent, attemptID, baseCommit, prior, false, nil)
}

func CreateSetupWorktree(ctx context.Context, source, privateParent string, id domain.ID, base string, prior *WorktreeContinuation) (domain.Worktree, error) {
	return createWorktreeFrom(ctx, source, privateParent, id, base, prior, true, nil)
}

func createWorktreeFrom(ctx context.Context, source, privateParent string, attemptID domain.ID, baseCommit string, prior *WorktreeContinuation, setup bool, registered func(string) error) (domain.Worktree, error) {
	source, err := exactWorktreeRoot(ctx, source)
	if err != nil {
		return domain.Worktree{}, err
	}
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
	if prior != nil {
		if err := prior.checkSource(ctx, source, base); err != nil {
			return domain.Worktree{}, err
		}
	}
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		if err := checkWorktreeFilters(ctx, source); err != nil {
			return domain.Worktree{}, err
		}
		if err := checkWorktreePathLFS(ctx, source, base); err != nil {
			return domain.Worktree{}, err
		}
		if _, err := git(ctx, source, "worktree", "add", "--detach", "--no-checkout", "--", path, base); err != nil {
			return domain.Worktree{}, err
		}
	} else if err != nil {
		return domain.Worktree{}, err
	} else if prior != nil || setup {
		return domain.Worktree{}, ErrWorktreeDirty
	}
	if err := checkWorktree(ctx, source, path, base); err != nil {
		return domain.Worktree{}, err
	}
	if registered != nil {
		if err := registered(path); err != nil {
			return domain.Worktree{}, err
		}
	}
	if err := checkoutWorktree(ctx, path, base); err != nil {
		return domain.Worktree{}, err
	}
	if prior != nil && !setup {
		stage, err := newWorktreeObjectStage(ctx, path)
		if err != nil {
			return domain.Worktree{}, err
		}
		defer stage.close()
		if err := prior.restore(base, func(args ...string) *exec.Cmd { return stage.command(ctx, args...) }); err != nil {
			return domain.Worktree{}, err
		}
	}
	return domain.Worktree{Path: path, BaseCommit: base, State: domain.WorktreeActive}, nil
}

func checkoutWorktree(ctx context.Context, path, base string) error {
	index, err := git(ctx, path, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return err
	}
	info, err := os.Lstat(strings.TrimSuffix(index, "\n"))
	if err == nil {
		if !info.Mode().IsRegular() {
			return ErrRootChanged
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	if len(entries) != 1 || entries[0].Name() != ".git" {
		return ErrWorktreeDirty
	}
	if err := checkWorktreeFilters(ctx, path); err != nil {
		return err
	}
	if err := checkWorktreePathLFS(ctx, path, base); err != nil {
		return err
	}
	_, err = git(ctx, path, "checkout", "--detach", base)
	return err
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
	if err := checkWorktreeFilters(ctx, path); err != nil {
		return err
	}
	if err := checkWorktreePathLFS(ctx, path, ""); err != nil {
		return err
	}
	if err := checkWorktreeIndex(ctx, path); err != nil {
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

func exactWorktreeRoot(ctx context.Context, source string) (string, error) {
	root, _, _, err := ResolveRoot(source)
	if err != nil {
		return "", err
	}
	marker, err := os.Lstat(filepath.Join(root, ".git"))
	if errors.Is(err, os.ErrNotExist) {
		gitDir, gitErr := git(ctx, root, "rev-parse", "--absolute-git-dir")
		if gitErr == nil && strings.TrimSuffix(gitDir, "\n") == root {
			return "", ErrPath
		}
		return "", ErrWorktreeUnavailable
	}
	if err != nil {
		return "", err
	}
	if !marker.IsDir() && !marker.Mode().IsRegular() {
		return "", ErrPath
	}
	top, err := git(ctx, root, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	if strings.TrimSuffix(top, "\n") != root {
		return "", ErrRootChanged
	}
	return root, nil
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
	head, err := detachedWorktreeHead(ctx, source, path)
	if err != nil {
		return err
	}
	if head != base {
		return ErrWorktreeDirty
	}
	return nil
}

func detachedWorktreeHead(ctx context.Context, source, path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() {
		return "", errors.Join(ErrRootChanged, err)
	}
	marker, err := os.Lstat(filepath.Join(path, ".git"))
	if err != nil || !marker.Mode().IsRegular() {
		return "", errors.Join(ErrRootChanged, err)
	}
	registered, err := worktreeRegistered(ctx, source, path)
	if err != nil {
		return "", err
	}
	if !registered {
		return "", ErrRootChanged
	}
	common, err := git(ctx, source, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", err
	}
	details, err := git(ctx, path, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir", "HEAD", "--abbrev-ref", "HEAD")
	if err != nil {
		return "", err
	}
	headAndBranch, ok := strings.CutPrefix(strings.TrimSuffix(details, "\n"), path+"\n"+common)
	head, branch, hasBranch := strings.Cut(headAndBranch, "\n")
	if !ok || !hasBranch || !commitID.MatchString(head) {
		return "", ErrRootChanged
	}
	if branch != "HEAD" {
		return "", ErrWorktreeDirty
	}
	return head, nil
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
	return gitWithIndex(ctx, path, "", args...)
}

func gitWithIndex(ctx context.Context, path, index string, args ...string) (string, error) {
	return worktreeGitResult(worktreeGitCommand(ctx, path, index, args...))
}

func worktreeGitResult(cmd *exec.Cmd) (string, error) {
	stdout := gitOutput{limit: 1024 * 1024}
	if err := runWorktreeGit(cmd, &stdout); err != nil {
		return "", err
	}
	if stdout.truncated {
		return "", ErrWorktreeGitOutput
	}
	return stdout.buffer.String(), nil
}

func gitWithOutput(ctx context.Context, path, index string, stdout io.Writer, args ...string) error {
	return runWorktreeGit(worktreeGitCommand(ctx, path, index, args...), stdout)
}

func runWorktreeGit(cmd *exec.Cmd, stdout io.Writer) error {
	stderr := gitOutput{limit: 16 * 1024}
	cmd.Stdout, cmd.Stderr = stdout, &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("Git 工作树操作失败：%s：%w", strings.TrimSpace(stderr.buffer.String()), err)
	}
	return nil
}

func worktreeGitCommand(ctx context.Context, path, index string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-replace-objects", "-C", path,
		"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "submodule.recurse=false",
		"-c", "filter.lfs.clean=", "-c", "filter.lfs.smudge=", "-c", "filter.lfs.process=", "-c", "filter.lfs.required=false"}, args...)...)
	if publication, ok := ctx.Value(publicationContextKey{}).(*PublicationGit); ok {
		cmd.Path = publication.gitPath
		cmd.Env = publication.localEnv()
		if index != "" {
			cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+index)
		}
		return cmd
	}
	for _, env := range os.Environ() {
		if !strings.HasPrefix(env, "GIT_") {
			cmd.Env = append(cmd.Env, env)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0", "GIT_GRAFT_FILE=/dev/null")
	if index != "" {
		cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+index)
	}
	return cmd
}

type gitOutput struct {
	buffer    bytes.Buffer
	limit     int
	truncated bool
}

func (o *gitOutput) Write(p []byte) (int, error) {
	count := len(p)
	if available := o.limit - o.buffer.Len(); count > available {
		o.truncated = true
		p = p[:available]
	}
	_, _ = o.buffer.Write(p)
	return count, nil
}
