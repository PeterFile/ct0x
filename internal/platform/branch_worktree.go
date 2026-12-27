package platform

import (
	"context"
	"regexp"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

var (
	branchCommit          = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
	branchBaseChanged     = domain.Problem{Code: domain.PreconditionFailed, Message: "仓库或基准提交已变化，请重新预览后再创建分支"}
	branchCheckoutFailed  = domain.Problem{Code: domain.PreconditionFailed, Message: "无法从固定提交创建独立工作树，原文件已保留。请检查仓库、Git 版本和私聊目录。"}
	branchCheckoutChanged = domain.Problem{Code: domain.PreconditionFailed, Message: "无法核对分支工作树或 Git 元数据，已保留原文件并停止执行"}
)

func branchSourceRevision(repo domain.ProjectRepository) string {
	return routeIdentity([]any{repo.ProjectID, repo.NodeID, repo.ID, repo.RootPath, repo.ResourceKey, repo.GitCommonPath, repo.GitCommonKey})
}

func (s *Service) branchRepository(ctx context.Context, r domain.Reader, project domain.Project, id domain.ID) (domain.ProjectRepository, error) {
	if project.ID == "" || id == "" {
		return domain.ProjectRepository{}, domain.Problem{Code: domain.Invalid, Message: "请在消息所属项目中选择已绑定的本机 Git 仓库"}
	}
	if project.NodeID != s.defaultNode {
		return domain.ProjectRepository{}, repositoryNode
	}
	if project.ArchivedAt != nil {
		return domain.ProjectRepository{}, archivedScope
	}
	repo, err := r.ProjectRepository(project.ID, id)
	if err != nil {
		return repo, err
	}
	if repo.ProjectID != project.ID || repo.ID != id || repo.NodeID != project.NodeID || repo.ResourceKey == "" ||
		repo.Primary && (repo.RootPath != project.RootPath || repo.ResourceKey != project.RootResourceKey) {
		return repo, repositoryChanged
	}
	_, err = s.inspectRepository(ctx, &repo)
	return repo, err
}

func branchHead(ctx context.Context, repo domain.ProjectRepository) (string, error) {
	head, err := workspacefs.ResolveWorktreeBase(ctx, repo.RootPath)
	if err != nil {
		return "", domain.Problem{Code: domain.PreconditionFailed, Message: "无法核对仓库的当前提交，请确认仓库已有提交"}
	}
	if _, err := checkedNodeRoot(localNodeRoot, repo.RootPath, repo.ResourceKey); err != nil {
		return "", err
	}
	return head, (&gitDirectory{path: repo.GitCommonPath, key: repo.GitCommonKey}).verify(repo.RootPath)
}

func (s *Service) BranchWorktreeBase(ctx context.Context, projectID, repositoryID domain.ID) (domain.BranchWorktree, error) {
	return view(ctx, s, func(r domain.Reader) (domain.BranchWorktree, error) {
		var base domain.BranchWorktree
		project, err := r.Project(projectID)
		if err != nil {
			return base, err
		}
		node, err := r.DefaultExecutionNode()
		if err != nil || node != s.defaultNode {
			return base, repositoryNode
		}
		repo, err := s.branchRepository(ctx, r, project, repositoryID)
		if err != nil {
			return base, err
		}
		base.BaseCommit, err = branchHead(ctx, repo)
		if err != nil {
			return domain.BranchWorktree{}, err
		}
		base.RepositoryID, base.RepositoryName, base.SourceRevision = repo.ID, repo.Name, branchSourceRevision(repo)
		return base, nil
	})
}

func (s *Service) admitBranchWorktree(ctx context.Context, r domain.Reader, c domain.DirectChat, a *directAdmission) error {
	base := c.Branch.Worktree
	if !branchCommit.MatchString(base.BaseCommit) || len(base.SourceRevision) != 64 {
		return domain.Invalid
	}
	repo, err := s.branchRepository(ctx, r, a.project, base.RepositoryID)
	if err != nil {
		return err
	}
	if branchSourceRevision(repo) != base.SourceRevision {
		return branchBaseChanged
	}
	a.repository = repo
	if c.WorktreeIdentity == "" {
		return nil
	}
	work, _, err := s.directWork(c.ID, false)
	if err != nil {
		return branchCheckoutChanged
	}
	a.checkout, err = workspacefs.InspectBranchWorktree(ctx, work, base.BaseCommit, c.WorktreeIdentity)
	if err != nil {
		return branchCheckoutChanged
	}
	return nil
}

func (j directJob) sameBranchWorktree(c domain.DirectChat) bool {
	if j.chat.Branch == nil || j.chat.Branch.Worktree == nil {
		return c.Branch == nil || c.Branch.Worktree == nil
	}
	return c.Branch != nil && c.Branch.Worktree != nil && *c.Branch.Worktree == *j.chat.Branch.Worktree && c.WorktreeIdentity == j.chat.WorktreeIdentity
}

func (s *Service) prepareDirectWork(ctx context.Context, j *directJob) (string, string, error) {
	if j.chat.Branch == nil || j.chat.Branch.Worktree == nil {
		return s.directWork(j.chat.ID, true)
	}
	check := func(r domain.Reader) error {
		t, err := j.current(r)
		if err != nil || !stoppedBeforeLaunch(t.Turn) {
			return domain.PreconditionFailed
		}
		_, err = s.currentDirectAdmission(ctx, r, *j)
		return err
	}
	if err := s.read(ctx, check); err != nil {
		return "", "", err
	}
	if j.chat.WorktreeIdentity != "" {
		return j.checkout.Path, j.checkout.Identity, nil
	}
	parent, _, err := s.directWork(j.chat.ID, true)
	if err != nil {
		return "", "", err
	}
	checkout, err := workspacefs.CreateBranchWorktree(ctx, parent, j.repository, j.chat.Branch.Worktree.BaseCommit)
	if err != nil {
		return "", "", branchCheckoutFailed
	}
	err = s.update(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
		if err := check(tx); err != nil {
			return err
		}
		return tx.BindBranchCheckout(j.turn, checkout.Identity)
	})
	if err != nil {
		return "", "", err
	}
	j.chat.WorktreeIdentity, j.checkout = checkout.Identity, checkout
	return checkout.Path, checkout.Identity, nil
}
