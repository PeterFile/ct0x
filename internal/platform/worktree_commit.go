package platform

import (
	"context"
	"encoding/hex"
	"strings"
	"unicode"
	"unicode/utf8"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

func validWorktreeApplyInput(in domain.WorktreeApplyInput) bool {
	if len(in.Revision) != 64 {
		return false
	}
	if _, err := hex.DecodeString(in.Revision); err != nil {
		return false
	}
	if (in.Mode == domain.WorktreeApplyThreeWay) != (in.MergeVersion != "") {
		return false
	}
	switch in.Mode {
	case "", domain.WorktreeApplyCurrent:
		if in.NewBranch != "" {
			return false
		}
	case domain.WorktreeApplyThreeWay:
		if in.NewBranch != "" || len(in.MergeVersion) != 64 {
			return false
		}
		if _, err := hex.DecodeString(in.MergeVersion); err != nil {
			return false
		}
	case domain.WorktreeApplyNewBranch:
		if in.NewBranch == "" || len(in.NewBranch) > 256 || strings.IndexFunc(in.NewBranch, unicode.IsControl) >= 0 {
			return false
		}
	default:
		return false
	}
	return validWorktreeMessage(in.Message) && (in.Author == (domain.WorktreeAuthor{}) || validWorktreeAuthor(in.Author))
}

func validWorktreeMessage(message string) bool {
	return len(message) <= 16*1024 && utf8.ValidString(message) && strings.IndexFunc(message, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\t'
	}) < 0
}

func validWorktreeAuthor(author domain.WorktreeAuthor) bool {
	valid := func(value string) bool {
		return value != "" && value == strings.TrimSpace(value) && utf8.ValidString(value) && len(value) <= 320 &&
			strings.IndexFunc(value, unicode.IsControl) < 0 && !strings.ContainsAny(value, "<>")
	}
	return valid(author.Name) && valid(author.Email) && strings.IndexFunc(author.Email, unicode.IsSpace) < 0
}

func matchesWorktreeApplication(application domain.WorktreeApplication, in domain.WorktreeApplyInput) bool {
	mode := application.Mode
	if mode == "" {
		mode = domain.WorktreeApplyCurrent
	}
	if application.Revision != in.Revision || (in.Mode != "" && in.Mode != mode) ||
		(in.NewBranch != "" && application.Branch != "refs/heads/"+in.NewBranch) {
		return false
	}
	if in.MergeVersion != "" && (application.Merge == nil || application.Merge.Version != in.MergeVersion) {
		return false
	}
	if in.Message == "" && in.Author == (domain.WorktreeAuthor{}) {
		return true
	}
	return application.CommitInfo != nil &&
		(in.Message == "" || in.Message == application.CommitInfo.Message) &&
		(in.Author == (domain.WorktreeAuthor{}) || in.Author == application.CommitInfo.Author)
}

func (s *Service) worktreeCommitDefaults(ctx context.Context, state worktreeReviewState) (string, domain.WorktreeAuthor, error) {
	task, err := view(ctx, s, func(r domain.Reader) (domain.TaskDetails, error) {
		return r.Task(state.turn.Scope, state.attempt.TaskID)
	})
	if err != nil {
		return "", domain.WorktreeAuthor{}, err
	}
	author, err := workspacefs.WorktreeGitAuthor(ctx, state.root)
	return task.Title, author, err
}

func (s *Service) worktreeCommitInfo(ctx context.Context, state worktreeReviewState, in domain.WorktreeApplyInput) (domain.WorktreeCommitInfo, error) {
	info := domain.WorktreeCommitInfo{Message: in.Message, Author: in.Author, Date: now()}
	if info.Message == "" || info.Author == (domain.WorktreeAuthor{}) {
		title, author, err := s.worktreeCommitDefaults(ctx, state)
		if err != nil {
			return info, err
		}
		if info.Message == "" {
			info.Message = strings.TrimSpace(title)
		}
		if info.Author == (domain.WorktreeAuthor{}) {
			info.Author = author
		}
	}
	if info.Message == "" || !validWorktreeMessage(info.Message) {
		return info, domain.Problem{Code: domain.Invalid, Message: "请填写有效的提交说明"}
	}
	if !validWorktreeAuthor(info.Author) {
		return info, domain.Problem{Code: domain.Invalid, Message: "请填写有效的提交作者姓名和邮箱"}
	}
	committer, err := workspacefs.WorktreeGitCommitter(ctx, state.root)
	if err != nil {
		return info, err
	}
	if !validWorktreeAuthor(committer) {
		committer = info.Author
	}
	info.Committer = committer
	return info, workspacefs.CheckWorktreeCommitInfo(ctx, state.root, info)
}
