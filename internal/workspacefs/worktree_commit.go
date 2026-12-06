//go:build unix

package workspacefs

import (
	"context"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

func WorktreeGitAuthor(ctx context.Context, source string) (domain.WorktreeAuthor, error) {
	return worktreeGitIdentity(ctx, source, "GIT_AUTHOR_IDENT")
}

func WorktreeGitCommitter(ctx context.Context, source string) (domain.WorktreeAuthor, error) {
	return worktreeGitIdentity(ctx, source, "GIT_COMMITTER_IDENT")
}

func worktreeGitIdentity(ctx context.Context, source, ident string) (domain.WorktreeAuthor, error) {
	return parseWorktreeGitIdentity(worktreeGitCommand(ctx, source, "", "var", ident))
}

func parseWorktreeGitIdentity(cmd *exec.Cmd) (domain.WorktreeAuthor, error) {
	var out domain.WorktreeAuthor
	raw, err := worktreeGitResult(cmd)
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 128 {
			return out, nil
		}
		return out, err
	}
	start := strings.LastIndex(raw, " <")
	end := strings.LastIndex(raw, "> ")
	if start < 1 || end < start+2 {
		return out, nil
	}
	return domain.WorktreeAuthor{Name: raw[:start], Email: raw[start+2 : end]}, nil
}

func prepareReviewedWorktreeCommit(ctx context.Context, source string, attemptID domain.ID, application domain.WorktreeApplication, promote func() error) (string, error) {
	return prepareWorktreeCommitAtRef(ctx, source, reviewWorktreeRef(attemptID, application.Tree), application, promote)
}

func prepareWorktreeCommitAtRef(ctx context.Context, source, ref string, application domain.WorktreeApplication, promote func() error) (string, error) {
	base, tree := application.ApplyBase(), application.ApplyTree()
	if prepared, err := findPreparedWorktreeCommit(ctx, source, ref, base, tree); err != nil || prepared != "" {
		if err == nil && application.CommitInfo != nil {
			err = CheckPreparedWorktreeCommitInfo(ctx, source, prepared, *application.CommitInfo)
		}
		return prepared, err
	}
	if application.Mode == domain.WorktreeApplyNewBranch {
		if err := CheckNewWorktreeBranch(ctx, source, application.Branch); err != nil {
			return "", err
		}
	} else if _, err := checkApplyTarget(ctx, source, application.Branch, base); err != nil {
		return "", err
	}
	if err := promote(); err != nil {
		return "", err
	}
	commit, err := createReviewedWorktreeCommit(ctx, source, tree, base, application.CommitInfo)
	if err != nil {
		return "", err
	}
	_, err = git(ctx, source, "update-ref", "--no-deref", ref, commit, "")
	return commit, err
}

func worktreeCommitCommand(ctx context.Context, source string, info domain.WorktreeCommitInfo, args ...string) *exec.Cmd {
	date := info.Date.Format(time.RFC3339)
	cmd := worktreeGitCommand(ctx, source, "", append([]string{"-c", "i18n.commitEncoding=UTF-8"}, args...)...)
	cmd.Env = append(cmd.Env,
		"GIT_AUTHOR_NAME="+info.Author.Name, "GIT_AUTHOR_EMAIL="+info.Author.Email, "GIT_AUTHOR_DATE="+date,
		"GIT_COMMITTER_NAME="+info.Committer.Name, "GIT_COMMITTER_EMAIL="+info.Committer.Email, "GIT_COMMITTER_DATE="+date)
	return cmd
}

func CheckWorktreeCommitInfo(ctx context.Context, source string, info domain.WorktreeCommitInfo) error {
	for _, role := range []struct {
		key      string
		identity domain.WorktreeAuthor
	}{{"GIT_AUTHOR_IDENT", info.Author}, {"GIT_COMMITTER_IDENT", info.Committer}} {
		actual, err := parseWorktreeGitIdentity(worktreeCommitCommand(ctx, source, info, "var", role.key))
		if err != nil {
			return err
		}
		if actual != role.identity {
			return domain.Problem{Code: domain.Invalid, Message: "Git 无法原样保存录入的作者或提交者，请检查姓名和邮箱的首尾字符"}
		}
	}
	return nil
}

func CheckPreparedWorktreeCommitInfo(ctx context.Context, source, commit string, info domain.WorktreeCommitInfo) error {
	raw, err := git(ctx, source, "-c", "i18n.logOutputEncoding=UTF-8", "show", "--no-patch", "--no-show-signature", "--format=format:%an%x00%ae%x00%cn%x00%ce%x00%at%x00%ct%x00%B", commit)
	if err != nil {
		return err
	}
	date := strconv.FormatInt(info.Date.Unix(), 10)
	expected := strings.Join([]string{info.Author.Name, info.Author.Email, info.Committer.Name, info.Committer.Email,
		date, date, info.Message + "\n"}, "\x00")
	if raw != expected {
		return ErrWorktreeReviewChanged
	}
	return nil
}

func createReviewedWorktreeCommit(ctx context.Context, source, tree, base string, info *domain.WorktreeCommitInfo) (string, error) {
	if info == nil {
		return "", ErrWorktreeReviewChanged
	}
	cmd := worktreeCommitCommand(ctx, source, *info, "commit-tree", tree, "--no-gpg-sign", "-p", base, "-F", "-")
	cmd.Stdin = strings.NewReader(info.Message + "\n")
	raw, err := worktreeGitResult(cmd)
	commit := strings.TrimSpace(raw)
	if err != nil || !commitID.MatchString(commit) {
		return "", errors.Join(ErrRootChanged, err)
	}
	return commit, nil
}

func WorktreeCurrentBlock(ctx context.Context, source, branch, base string) (string, error) {
	var reasons []string
	if _, err := checkApplyTarget(ctx, source, branch, base); err != nil {
		if !errors.Is(err, ErrWorktreeReviewChanged) {
			return "", err
		}
		reasons = append(reasons, "源分支或当前检出版本已变化")
	}
	var status worktreeStatus
	switch err := checkWorktreeFilters(ctx, source); {
	case errors.Is(err, ErrWorktreeFilters):
		reasons = append(reasons, "源仓库配置了外部 Git 文件过滤器")
	case err != nil:
		return "", err
	default:
		if err := gitWithOutput(ctx, source, "", &status, "status", "--porcelain=v1", "-z", "--untracked-files=normal", "--ignore-submodules=none"); err != nil {
			return "", err
		}
		if status.changed {
			reasons = append(reasons, "源工作区含未提交或未跟踪文件")
		}
	}
	if len(reasons) == 0 {
		return "", nil
	}
	return strings.Join(reasons, "，") + "，可以合入新分支。", nil
}

type worktreeStatus struct {
	changed bool
}

func (s *worktreeStatus) Write(data []byte) (int, error) {
	s.changed = s.changed || len(data) > 0
	return len(data), nil
}

func CheckNewWorktreeBranch(ctx context.Context, source, branch string) error {
	if !strings.HasPrefix(branch, "refs/heads/") {
		return domain.Invalid
	}
	if _, err := git(ctx, source, "check-ref-format", branch); err != nil {
		return domain.Invalid
	}
	_, err := git(ctx, source, "show-ref", "--exists", branch)
	if err == nil {
		return domain.Problem{Code: domain.Conflict, Message: "新分支名称已存在"}
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if exit.ExitCode() == 2 {
			return nil
		}
		if exit.ExitCode() == 1 {
			return domain.Problem{Code: domain.Conflict, Message: "无法确认新分支名称可用，请检查现有引用或更换名称"}
		}
	}
	return err
}

func CreateReviewedWorktreeBranch(ctx context.Context, source, branch, commit string, beforeCommit func() error) error {
	if !commitID.MatchString(commit) || !strings.HasPrefix(branch, "refs/heads/") {
		return ErrWorktreeReviewChanged
	}
	if _, err := git(ctx, source, "check-ref-format", branch); err != nil {
		return errors.Join(ErrWorktreeUnapplied, err)
	}
	cmd := worktreeGitCommand(ctx, source, "", "update-ref", "--stdin")
	tx, err := prepareWorktreeRefTransaction(cmd, "option no-deref\ncreate "+branch+" "+commit+"\n")
	if err != nil {
		return errors.Join(ErrWorktreeUnapplied, err)
	}
	defer tx.abort()
	if beforeCommit != nil {
		if err := beforeCommit(); err != nil {
			return err
		}
	}
	if err := tx.commit(); err != nil {
		return errors.Join(ErrWorktreeReconcile, err)
	}
	return nil
}
