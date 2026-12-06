//go:build unix

package workspacefs

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

var (
	ErrWorktreeUnapplied = errors.New("Git 合入未修改源目录、索引或分支")
	ErrWorktreeReconcile = errors.New("Git 合入状态未确认，已保留 Git 与目录状态供对账")
)

type worktreeApplyLease struct {
	source    string
	stage     string
	index     string
	owner     *os.File
	resumed   bool
	untracked string
}

func CleanupAppliedWorktreeTransaction(ctx context.Context, source, branch, base, commit string) error {
	source, err := exactWorktreeRoot(ctx, source)
	if err != nil {
		return err
	}
	stage, index, err := worktreeApplyPaths(ctx, source, branch, base, commit)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(stage); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if _, err := preparedWorktreeTree(ctx, source, base, commit); err != nil {
		return err
	}
	owner, err := lockWorktreeApplyOwner(stage, false)
	if err != nil {
		return errors.Join(ErrWorktreeReconcile, err)
	}
	defer owner.Close()
	applied, err := WorktreeCommitApplied(ctx, source, branch, commit)
	if err != nil || !applied {
		return errors.Join(ErrWorktreeReconcile, err)
	}
	if _, err := os.Lstat(index + ".lock"); err == nil {
		lease := worktreeApplyLease{index: index, owner: owner}
		if err := lease.verifyLock(); err != nil {
			return errors.Join(ErrWorktreeReconcile, err)
		}
		if err := os.Remove(index + ".lock"); err != nil {
			return errors.Join(ErrWorktreeReconcile, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return errors.Join(ErrWorktreeReconcile, err)
	}
	return os.RemoveAll(stage)
}

func WorktreeApplyUnstarted(ctx context.Context, source, branch, base, commit string) (bool, error) {
	source, err := exactWorktreeRoot(ctx, source)
	if err != nil {
		return false, err
	}
	if _, err := preparedWorktreeTree(ctx, source, base, commit); err != nil {
		return false, err
	}
	if !strings.HasPrefix(branch, "refs/heads/") {
		return false, nil
	}
	if _, err := git(ctx, source, "check-ref-format", branch); err != nil {
		return false, err
	}
	stage, index, err := worktreeApplyPaths(ctx, source, branch, base, commit)
	if err != nil {
		return false, err
	}
	common, err := git(ctx, source, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return false, err
	}
	common = strings.TrimSuffix(common, "\n")
	artifacts := []string{stage, index + ".lock", filepath.Join(filepath.Dir(index), "HEAD.lock"),
		filepath.Join(common, branch+".lock"), filepath.Join(common, "packed-refs.lock"),
		filepath.Join(common, "reftable", "tables.list.lock")}
	artifacts = append(artifacts, worktreeOperationPaths(filepath.Dir(index))...)
	clean, err := unstartedWorktreePaths(ctx, source, branch, base, artifacts)
	if err != nil || !clean {
		return false, err
	}
	if err := checkWorktreeFilters(ctx, source); err != nil {
		return false, err
	}
	if err := checkWorktreePathLFS(ctx, source, ""); err != nil {
		return false, err
	}
	if err := checkWorktreeIndex(ctx, source); err != nil {
		if errors.Is(err, ErrWorktreeDirty) {
			return false, nil
		}
		return false, err
	}
	status, err := git(ctx, source, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil || status != "" {
		return false, err
	}
	return unstartedWorktreePaths(ctx, source, branch, base, artifacts)
}

func unstartedWorktreePaths(ctx context.Context, source, branch, base string, artifacts []string) (bool, error) {
	clean, err := noWorktreeArtifacts(artifacts)
	if err != nil || !clean {
		return false, err
	}
	if _, err := checkApplyTarget(ctx, source, branch, base); err != nil {
		if errors.Is(err, ErrWorktreeReviewChanged) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func noWorktreeArtifacts(artifacts []string) (bool, error) {
	for _, path := range artifacts {
		if _, err := os.Lstat(path); err == nil {
			return false, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	return true, nil
}

func worktreeOperationPaths(gitDir string) []string {
	markers := []string{"MERGE_HEAD", "MERGE_MSG", "MERGE_MODE", "CHERRY_PICK_HEAD", "REVERT_HEAD", "REBASE_HEAD",
		"BISECT_START", "SQUASH_MSG", "sequencer", "rebase-apply", "rebase-merge"}
	for i, marker := range markers {
		markers[i] = filepath.Join(gitDir, marker)
	}
	return markers
}

func applyWorktreeTransaction(ctx context.Context, source, branch, base, commit, tree, repository string) (result error) {
	stage, index, err := worktreeApplyPaths(ctx, source, branch, base, commit)
	if err != nil {
		return err
	}
	_, stageErr := os.Lstat(stage)
	resumed := stageErr == nil
	if stageErr != nil && !errors.Is(stageErr, os.ErrNotExist) {
		return errors.Join(ErrWorktreeReconcile, stageErr)
	}
	head, err := checkApplyTarget(ctx, source, branch, base, commit)
	if err != nil {
		return worktreeApplyFailure(err, resumed)
	}
	if head == commit && !resumed {
		return nil
	}
	lease, err := lockWorktreeIndex(source, stage, index)
	if err != nil {
		return worktreeApplyFailure(err, resumed || errors.Is(err, ErrWorktreeReconcile))
	}
	defer func() {
		pending := result != nil && (lease.resumed || errors.Is(result, ErrWorktreeReconcile))
		if err := lease.close(pending); err != nil {
			result = errors.Join(result, err)
			pending = true
		}
		if result != nil {
			result = worktreeApplyFailure(result, pending)
		}
	}()
	if head == commit {
		return nil
	}
	format, err := git(ctx, source, "rev-parse", "--show-ref-format")
	if err != nil {
		return err
	}
	if strings.TrimSuffix(format, "\n") != "files" {
		return errors.New("当前 Git 引用格式不支持受保护的工作树合入")
	}
	if clear, err := noWorktreeArtifacts(worktreeOperationPaths(filepath.Dir(index))); err != nil || !clear {
		return errors.Join(ErrWorktreeDirty, err)
	}
	transaction, err := prepareReviewedWorktreeRef(ctx, lease, branch, base, commit)
	if err != nil {
		return err
	}
	defer transaction.abort()
	if repository != "" {
		actual, err := WorktreeMergeRepository(ctx, source)
		if err != nil || actual != repository {
			return errors.Join(ErrWorktreeReviewChanged, err)
		}
		lease.untracked = "--untracked-files=no"
	}
	if err := lease.prepareIndex(ctx, base, commit, tree); err != nil {
		return err
	}
	if err := lease.verifyLock(); err != nil {
		return errors.Join(ErrWorktreeReconcile, err)
	}
	if err := publishWorktreeIndex(lease.privateIndex(), index); err != nil {
		return errors.Join(ErrWorktreeReconcile, err)
	}
	if err := transaction.commit(); err != nil {
		return errors.Join(ErrWorktreeReconcile, err)
	}
	if _, err := checkApplyTarget(ctx, source, branch, commit); err != nil {
		return errors.Join(ErrWorktreeReconcile, err)
	}
	return nil
}

func worktreeApplyPaths(ctx context.Context, source, branch, base, commit string) (string, string, error) {
	index, err := git(ctx, source, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return "", "", err
	}
	index = strings.TrimSuffix(index, "\n")
	if !filepath.IsAbs(index) {
		return "", "", ErrRootChanged
	}
	intent := sha256.Sum256([]byte(branch + "\x00" + base + "\x00" + commit))
	return filepath.Join(filepath.Dir(index), fmt.Sprintf("agent-workspace-apply-%x", intent)), index, nil
}

func worktreeApplyFailure(err error, possibleSideEffects bool) error {
	if possibleSideEffects {
		return errors.Join(ErrWorktreeReconcile, err)
	}
	return errors.Join(ErrWorktreeUnapplied, err)
}

func lockWorktreeIndex(source, stage, index string) (*worktreeApplyLease, error) {
	mkdirErr := os.Mkdir(stage, 0700)
	if mkdirErr != nil && !errors.Is(mkdirErr, os.ErrExist) {
		return nil, mkdirErr
	}
	owner, err := lockWorktreeApplyOwner(stage, true)
	if err != nil {
		if mkdirErr == nil {
			return nil, errors.Join(ErrWorktreeReconcile, err)
		}
		return nil, err
	}
	lease := &worktreeApplyLease{source: source, stage: stage, index: index, owner: owner, resumed: mkdirErr != nil, untracked: "--untracked-files=all"}
	linkErr := os.Link(filepath.Join(stage, "owner"), index+".lock")
	if linkErr != nil && !errors.Is(linkErr, os.ErrExist) {
		err := discardUnusedWorktreeApply(stage, lease.resumed, linkErr)
		owner.Close()
		return nil, err
	}
	if err := lease.verifyLock(); err != nil {
		if errors.Is(linkErr, os.ErrExist) {
			err = discardUnusedWorktreeApply(stage, lease.resumed, err)
		} else {
			err = errors.Join(ErrWorktreeReconcile, err)
		}
		owner.Close()
		return nil, err
	}
	return lease, nil
}

func discardUnusedWorktreeApply(stage string, resumed bool, cause error) error {
	if !resumed {
		if err := os.RemoveAll(stage); err != nil {
			return errors.Join(ErrWorktreeReconcile, cause, err)
		}
	}
	return cause
}

func lockWorktreeApplyOwner(stage string, create bool) (*os.File, error) {
	info, err := os.Lstat(stage)
	if err != nil || !privateStageDir(info) {
		return nil, errors.Join(ErrRootChanged, err)
	}
	flags := os.O_RDWR | unix.O_NOFOLLOW
	if create {
		flags |= os.O_CREATE
	}
	owner, err := os.OpenFile(filepath.Join(stage, "owner"), flags, 0600)
	if err != nil {
		return nil, err
	}
	if info, err := owner.Stat(); err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		owner.Close()
		return nil, errors.Join(ErrRootChanged, err)
	}
	if err := unix.Flock(int(owner.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		owner.Close()
		return nil, errors.Join(ErrWorktreeDirty, err)
	}
	return owner, nil
}

func (s *worktreeApplyLease) verifyLock() error {
	owner, err := s.owner.Stat()
	if err != nil {
		return err
	}
	actual, err := os.Lstat(s.index + ".lock")
	if err != nil || !os.SameFile(owner, actual) {
		return errors.Join(ErrWorktreeDirty, err)
	}
	return nil
}

func (s *worktreeApplyLease) close(keepStage bool) error {
	defer s.owner.Close()
	if err := s.verifyLock(); err != nil {
		return err
	}
	if err := os.Remove(s.index + ".lock"); err != nil {
		return err
	}
	if !keepStage {
		return os.RemoveAll(s.stage)
	}
	return nil
}

func (s *worktreeApplyLease) prepareIndex(ctx context.Context, base, commit, tree string) error {
	if err := checkWorktreeFilters(ctx, s.source); err != nil {
		return err
	}
	if err := checkWorktreePathLFS(ctx, s.source, ""); err != nil {
		return err
	}
	if err := checkWorktreePathLFS(ctx, s.source, commit); err != nil {
		return err
	}
	private := s.privateGitDir()
	privateHead, err := os.ReadFile(filepath.Join(private, "HEAD"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.Join(ErrWorktreeReconcile, err)
	}
	if string(privateHead) == commit+"\n" {
		if err := s.verifySourceIndex(ctx, base, tree); err != nil {
			return errors.Join(ErrWorktreeReconcile, err)
		}
		return s.verifyPreparedIndex(ctx, tree)
	}
	if len(privateHead) != 0 && string(privateHead) != base+"\n" {
		return ErrWorktreeReconcile
	}
	if err := checkWorktreeIndex(ctx, s.source); err != nil {
		return err
	}
	status, err := git(ctx, s.source, "status", "--porcelain=v1", "-z", s.untracked, "--ignore-submodules=none")
	if err != nil {
		return err
	}
	if status != "" {
		if len(privateHead) != 0 {
			return ErrWorktreeReconcile
		}
		return ErrWorktreeDirty
	}
	if err := s.startPrivateGit(ctx, base); err != nil {
		return err
	}
	config, err := s.git(ctx, "config", "--includes", "--null", "--name-only", "--list")
	if err != nil {
		return err
	}
	if hasWorktreeFilters(config) {
		return ErrWorktreeFilters
	}
	if err := s.checkLFS(ctx, commit); err != nil {
		return err
	}
	if _, err := s.git(ctx, "merge", "--ff-only", "--no-autostash", "--no-overwrite-ignore", "--no-edit", commit); err != nil {
		status, statusErr := git(ctx, s.source, "status", "--porcelain=v1", "-z", s.untracked, "--ignore-submodules=none")
		if statusErr != nil || status != "" {
			return errors.Join(ErrWorktreeReconcile, err, statusErr)
		}
		return err
	}
	return s.verifyPreparedIndex(ctx, tree)
}

func (s *worktreeApplyLease) verifySourceIndex(ctx context.Context, base, reviewedTree string) error {
	if err := checkWorktreeIndex(ctx, s.source); err != nil {
		return err
	}
	matched, err := worktreeIndexMatches(ctx, s.source, base, reviewedTree)
	if err != nil {
		return err
	}
	if !matched {
		return ErrWorktreeDirty
	}
	return nil
}

func (s *worktreeApplyLease) startPrivateGit(ctx context.Context, base string) error {
	private := s.privateGitDir()
	if err := os.RemoveAll(private); err != nil {
		return err
	}
	if err := os.Mkdir(private, 0700); err != nil {
		return err
	}
	common, err := git(ctx, s.source, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(private, "commondir"), []byte(common), 0600); err != nil {
		return err
	}
	config := filepath.Join(filepath.Dir(s.index), "config.worktree")
	if _, err := os.Lstat(config); err == nil {
		if err := os.Symlink(config, filepath.Join(private, "config.worktree")); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := copyWorktreeIndex(s.index, s.privateIndex()); err != nil {
		return err
	}
	if _, err := gitWithIndex(ctx, s.source, s.privateIndex(), "update-index", "--no-split-index"); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(private, "HEAD"), []byte(base+"\n"), 0600)
}

func (s *worktreeApplyLease) privateGitDir() string { return filepath.Join(s.stage, "git") }

func (s *worktreeApplyLease) privateIndex() string { return filepath.Join(s.privateGitDir(), "index") }

func (s *worktreeApplyLease) git(ctx context.Context, args ...string) (string, error) {
	if err := s.verifyLock(); err != nil {
		return "", err
	}
	return worktreeGitResult(s.command(ctx, args...))
}

func (s *worktreeApplyLease) command(ctx context.Context, args ...string) *exec.Cmd {
	command := worktreeGitCommand(ctx, s.source, "", append([]string{
		"--git-dir=" + s.privateGitDir(), "--work-tree=" + s.source,
		"-c", "core.bare=false", "-c", "gc.auto=0", "-c", "maintenance.auto=false",
	}, args...)...)
	command.ExtraFiles = []*os.File{s.owner}
	return command
}

func (s *worktreeApplyLease) checkLFS(ctx context.Context, tree string) error {
	if err := s.verifyLock(); err != nil {
		return err
	}
	return checkWorktreeLFS(func(args ...string) *exec.Cmd { return s.command(ctx, args...) }, tree)
}

func (s *worktreeApplyLease) verifyPreparedIndex(ctx context.Context, tree string) error {
	config, err := s.git(ctx, "config", "--includes", "--null", "--name-only", "--list")
	if err != nil {
		return errors.Join(ErrWorktreeReconcile, err)
	}
	if hasWorktreeFilters(config) {
		return errors.Join(ErrWorktreeReconcile, ErrWorktreeFilters)
	}
	if err := s.checkLFS(ctx, ""); err != nil {
		return errors.Join(ErrWorktreeReconcile, err)
	}
	indexTree, err := s.git(ctx, "rev-parse", "--verify", "HEAD^{tree}")
	if err != nil || strings.TrimSuffix(indexTree, "\n") != tree {
		return errors.Join(ErrWorktreeReconcile, err)
	}
	status, err := s.git(ctx, "status", "--porcelain=v1", "-z", s.untracked, "--ignore-submodules=none")
	if err != nil || status != "" {
		return errors.Join(ErrWorktreeReconcile, err)
	}
	if _, err := gitWithIndex(ctx, s.source, s.privateIndex(), "diff-files", "--quiet", "--no-ext-diff", "--no-textconv", "--ignore-submodules=none", "--"); err != nil {
		return errors.Join(ErrWorktreeReconcile, err)
	}
	return nil
}

func copyWorktreeIndex(from, to string) error {
	input, err := os.OpenFile(from, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer input.Close()
	if info, err := input.Stat(); err != nil || !info.Mode().IsRegular() {
		return errors.Join(ErrRootChanged, err)
	}
	output, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(output, input)
	return errors.Join(copyErr, output.Sync(), output.Close())
}

func publishWorktreeIndex(from, to string) error {
	info, err := os.Lstat(to)
	if err != nil || !info.Mode().IsRegular() {
		return errors.Join(ErrRootChanged, err)
	}
	temp, err := os.MkdirTemp(filepath.Dir(to), ".agent-workspace-index-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	index := filepath.Join(temp, "index")
	if err := copyWorktreeIndex(from, index); err != nil {
		return err
	}
	if err := os.Chmod(index, info.Mode().Perm()); err != nil {
		return err
	}
	if err := os.Rename(index, to); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(to))
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

type worktreeRefTransaction struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr gitOutput
	done   bool
}

func prepareReviewedWorktreeRef(ctx context.Context, lease *worktreeApplyLease, branch, base, commit string) (*worktreeRefTransaction, error) {
	tx, err := prepareWorktreeRef(ctx, lease, base, commit)
	if err != nil {
		return nil, err
	}
	direct, err := worktreeBranch(ctx, lease.source)
	if err != nil || direct != branch {
		tx.abort()
		return nil, errors.Join(ErrWorktreeReviewChanged, err)
	}
	resolved, err := git(ctx, lease.source, "symbolic-ref", "--quiet", "HEAD")
	if err != nil || strings.TrimSuffix(resolved, "\n") != branch {
		tx.abort()
		return nil, errors.Join(ErrWorktreeReviewChanged, err)
	}
	return tx, nil
}

func prepareWorktreeRef(ctx context.Context, lease *worktreeApplyLease, base, commit string) (*worktreeRefTransaction, error) {
	cmd := worktreeGitCommand(ctx, lease.source, "", "update-ref", "--stdin")
	cmd.ExtraFiles = []*os.File{lease.owner}
	return prepareWorktreeRefTransaction(cmd, "update HEAD "+commit+" "+base+"\n")
}

func prepareWorktreeRefTransaction(cmd *exec.Cmd, update string) (*worktreeRefTransaction, error) {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return nil, err
	}
	tx := &worktreeRefTransaction{cmd: cmd, stdin: stdin, stdout: stdout, stderr: gitOutput{limit: 16 * 1024}}
	cmd.Stderr = &tx.stderr
	cmd.Cancel = stdin.Close
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		stdin.Close()
		stdout.Close()
		return nil, err
	}
	if err := tx.exchange("start\n"+update+"prepare\n", "start: ok\nprepare: ok\n"); err != nil {
		return nil, errors.Join(ErrWorktreeReviewChanged, err, tx.wait())
	}
	return tx, nil
}

func (tx *worktreeRefTransaction) exchange(command, expected string) error {
	if _, err := io.WriteString(tx.stdin, command); err != nil {
		return err
	}
	response := make([]byte, len(expected))
	if _, err := io.ReadFull(tx.stdout, response); err != nil {
		return err
	}
	if string(response) != expected {
		return errors.New("Git 引用事务返回了意外响应")
	}
	return nil
}

func (tx *worktreeRefTransaction) commit() error {
	err := tx.exchange("commit\n", "commit: ok\n")
	return errors.Join(err, tx.wait())
}

func (tx *worktreeRefTransaction) abort() {
	if !tx.done {
		_ = tx.wait()
	}
}

func (tx *worktreeRefTransaction) wait() error {
	tx.done = true
	tx.stdin.Close()
	if err := tx.cmd.Wait(); err != nil {
		return fmt.Errorf("Git 引用事务未完成：%s：%w", strings.TrimSpace(tx.stderr.buffer.String()), err)
	}
	return nil
}
