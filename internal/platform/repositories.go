package platform

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

var (
	repositoryChanged = domain.Problem{Code: domain.PreconditionFailed, Message: "仓库目录或 Git 共享目录已变更，请重新核对仓库"}
	repositoryOverlap = domain.Problem{Code: domain.Conflict, Message: "此目录与已绑定的项目或仓库重叠，或共用同一 Git 目录"}
	repositoryNode    = domain.Problem{Code: domain.Forbidden, Message: "只能在项目所属的本机节点管理仓库"}
)

func (s *Service) ProjectRepositories(ctx context.Context, projectID domain.ID) ([]domain.ProjectRepository, error) {
	return view(ctx, s, func(r domain.Reader) ([]domain.ProjectRepository, error) {
		project, err := r.Project(projectID)
		if err != nil {
			return nil, err
		}
		return s.projectRepositories(ctx, r, project)
	})
}

func (s *Service) projectRepositories(ctx context.Context, r domain.Reader, project domain.Project) ([]domain.ProjectRepository, error) {
	if project.NodeID != s.defaultNode {
		return nil, repositoryNode
	}
	repos, err := r.ProjectRepositories(project.ID)
	if err != nil || project.RootPath == "" || len(repos) > 0 && repos[0].Primary {
		return repos, err
	}
	if _, err := os.Lstat(filepath.Join(project.RootPath, ".git")); errors.Is(err, os.ErrNotExist) {
		return repos, nil
	}
	primary := project.PrimaryRepository()
	if _, err := s.inspectRepository(ctx, &primary); err != nil {
		return nil, err
	}
	return append([]domain.ProjectRepository{primary}, repos...), nil
}

func (s *Service) checkedRepository(ctx context.Context, repo domain.ProjectRepository) (NodeRoot, error) {
	return s.inspectRepository(ctx, &repo)
}

func (s *Service) inspectRepository(ctx context.Context, repo *domain.ProjectRepository) (NodeRoot, error) {
	if repo.NodeID != s.defaultNode {
		return NodeRoot{}, repositoryNode
	}
	root, err := s.resolveProjectDirectory(s.nodes[repo.NodeID], repo.RootPath)
	if err == documentOverlap {
		return NodeRoot{}, err
	}
	if err != nil || root.ResourceKey == "" || repo.ResourceKey != "" && (repo.RootPath != root.Path || repo.ResourceKey != root.ResourceKey) {
		if repo.ResourceKey != "" {
			return NodeRoot{}, repositoryChanged
		}
		return NodeRoot{}, domain.Problem{Code: domain.Invalid, Message: "仓库目录无法解析"}
	}
	if err := s.validateProjectRoot(repo.NodeID, root.Path); err != nil {
		return NodeRoot{}, err
	}
	common := projectGitDirectory(root.LocalPath)
	if common.err != nil || common.key == "" || repo.GitCommonKey != "" && (repo.GitCommonKey != common.key || repo.GitCommonPath != common.path) {
		if repo.ResourceKey != "" {
			return NodeRoot{}, repositoryChanged
		}
		return NodeRoot{}, domain.Problem{Code: domain.Invalid, Message: "请选择 Git 仓库根目录"}
	}
	if err := s.validateProjectRoot(repo.NodeID, common.path); err != nil {
		return NodeRoot{}, err
	}
	if err := workspacefs.CheckRepositoryRoot(ctx, root.LocalPath, common.path); err != nil {
		return NodeRoot{}, domain.Problem{Code: domain.Invalid, Message: "请选择 Git 仓库根目录或已登记的工作树"}
	}
	repo.RootPath, repo.ResourceKey = root.Path, root.ResourceKey
	repo.GitCommonPath, repo.GitCommonKey = common.path, common.key
	return root, nil
}

func repositoriesOverlap(a, b domain.ProjectRepository) bool {
	if a.ResourceKey == b.ResourceKey || documentDirectoriesOverlap(a.RootPath, b.RootPath) {
		return true
	}
	if b.GitCommonKey == "" {
		common := projectGitDirectory(b.RootPath)
		b.GitCommonKey, b.GitCommonPath = common.key, common.path
	}
	return b.GitCommonKey != "" && (a.GitCommonKey == b.GitCommonKey || documentDirectoriesOverlap(a.RootPath, b.GitCommonPath)) ||
		documentDirectoriesOverlap(a.GitCommonPath, b.RootPath)
}

func checkProjectBindings(r domain.Reader, project domain.Project) error {
	if project.RootPath == "" {
		return nil
	}
	repos, err := r.RepositoryBindings(project.NodeID)
	if err != nil {
		return err
	}
	for _, repo := range repos {
		if repositoriesOverlap(repo, project.PrimaryRepository()) {
			return repositoryOverlap
		}
	}
	return nil
}

func (s *Service) checkRepositoryAvailable(r domain.Reader, repo domain.ProjectRepository) error {
	repos, err := r.RepositoryBindings(repo.NodeID)
	if err != nil {
		return err
	}
	for _, other := range repos {
		if repositoriesOverlap(repo, other) {
			return repositoryOverlap
		}
	}
	q := domain.PageQuery{Limit: 200}
	for {
		page, err := r.Projects(q)
		if err != nil {
			return err
		}
		for _, p := range page.Items {
			if p.RootPath == "" {
				continue
			}
			other := p.PrimaryRepository()
			if p.NodeID != repo.NodeID {
				node, err := s.executionNode(p.NodeID)
				if err != nil {
					continue
				}
				mapped, err := node.ResolveRoot(p.RootPath)
				if err != nil || mapped.LocalPath == "" {
					continue
				}
				local, err := localNodeRoot(mapped.LocalPath)
				if err != nil {
					continue
				}
				other.RootPath, other.ResourceKey = local.Path, local.ResourceKey
			}
			if repositoriesOverlap(repo, other) {
				return repositoryOverlap
			}
		}
		if page.NextCursor == "" {
			return nil
		}
		q.Before = page.NextCursor
	}
}

func (s *Service) validateRepositoryName(ctx context.Context, r domain.Reader, repo *domain.ProjectRepository) error {
	if strings.ContainsAny(repo.Name, "/\\") || strings.IndexFunc(repo.Name, unicode.IsControl) >= 0 {
		return domain.Problem{Code: domain.Invalid, Message: "仓库名称不能包含路径分隔符或控制字符"}
	}
	repo.Name = strings.TrimSpace(repo.Name)
	if repo.Name == "" || !utf8.ValidString(repo.Name) || len(repo.Name) > 256 {
		return domain.Problem{Code: domain.Invalid, Message: "请填写有效的仓库名称"}
	}
	p, err := r.Project(repo.ProjectID)
	if err != nil {
		return err
	}
	repos, err := s.projectRepositories(ctx, r, p)
	if err != nil {
		return err
	}
	for _, peer := range repos {
		if repo.ID != peer.ID && strings.EqualFold(repo.Name, strings.TrimSpace(peer.Name)) {
			return domain.Problem{Code: domain.Conflict, Message: "此项目已有同名仓库，请更换名称"}
		}
	}
	return nil
}

func saveRepository(tx domain.Transaction, events *[]domain.Event, repo domain.ProjectRepository) (domain.ProjectRepository, error) {
	if !workspacefs.ValidRepositorySetupPath(repo.SetupPath) {
		return repo, domain.Problem{Code: domain.Invalid, Message: "初始化脚本须使用仓库内的相对路径，不得包含上级目录或 Git 管理目录"}
	}
	repo.Revision++
	repo.HasTrust = repo.SetupTrust != ""
	if err := tx.SaveProjectRepository(repo); err != nil {
		if errors.Is(err, domain.Conflict) {
			return repo, domain.Problem{Code: domain.Conflict, Message: "仓库名称或目录已被使用"}
		}
		return repo, err
	}
	emit(events, domain.EventProject, domain.Scope{ProjectID: repo.ProjectID}, repo.ProjectID)
	return repo, nil
}

func (s *Service) AddProjectRepository(ctx context.Context, project domain.ID, in domain.ProjectRepositoryInput, m domain.Mutation) (domain.ProjectRepository, error) {
	return mutateScope(ctx, s, "add_repository", domain.LocalUser, domain.Scope{ProjectID: project}, m, func(tx domain.Transaction, events *[]domain.Event) (domain.ProjectRepository, error) {
		p, err := tx.Project(project)
		if err != nil {
			return domain.ProjectRepository{}, err
		}
		repo := domain.ProjectRepository{ID: newID(), ProjectID: project, NodeID: p.NodeID, Name: in.Name, RootPath: in.RootPath, SetupPath: in.SetupPath}
		if _, err := s.inspectRepository(ctx, &repo); err != nil {
			return repo, err
		}
		if err := s.checkRepositoryAvailable(tx, repo); err != nil {
			return repo, err
		}
		if repo.Name == "" {
			repo.Name = filepath.Base(repo.RootPath)
		}
		if err := s.validateRepositoryName(ctx, tx, &repo); err != nil {
			return repo, err
		}
		if repo.SetupPath == "" {
			repo.SetupPath = domain.DefaultRepositorySetupPath
		}
		return saveRepository(tx, events, repo)
	})
}

func (s *Service) UpdateProjectRepository(ctx context.Context, project, id domain.ID, in domain.ProjectRepositoryUpdate, m domain.Mutation) (domain.ProjectRepository, error) {
	return mutateScope(ctx, s, "update_repository:"+string(id), domain.LocalUser, domain.Scope{ProjectID: project}, m, func(tx domain.Transaction, events *[]domain.Event) (domain.ProjectRepository, error) {
		repo, err := tx.ProjectRepository(project, id)
		if err != nil {
			return repo, err
		}
		if in.Revision != repo.Revision {
			return repo, domain.Problem{Code: domain.PreconditionFailed, Message: "仓库设置已更新，请重新读取"}
		}
		if in.Name == nil && in.SetupPath == nil || repo.Primary && in.Name != nil {
			return repo, domain.Invalid
		}
		if _, err := s.inspectRepository(ctx, &repo); err != nil {
			return repo, err
		}
		if in.Name != nil {
			repo.Name = *in.Name
			if err := s.validateRepositoryName(ctx, tx, &repo); err != nil {
				return repo, err
			}
		}
		if in.SetupPath != nil && *in.SetupPath != repo.SetupPath {
			repo.SetupPath = *in.SetupPath
			repo.SetupTrust = ""
		}
		return saveRepository(tx, events, repo)
	})
}

func (s *Service) RemoveProjectRepository(ctx context.Context, project, id domain.ID, m domain.Mutation) (domain.ProjectRepository, error) {
	scope := domain.Scope{ProjectID: project}
	return mutateScope(ctx, s, "remove_repository:"+string(id), domain.LocalUser, scope, m, func(tx domain.Transaction, events *[]domain.Event) (domain.ProjectRepository, error) {
		repo, err := tx.ProjectRepository(project, id)
		if err != nil {
			return repo, err
		}
		if repo.NodeID != s.defaultNode {
			return repo, repositoryNode
		}
		if repo.Primary {
			return repo, domain.Problem{Code: domain.Conflict, Message: "主仓库与项目目录绑定，不能单独移除"}
		}
		if err := tx.RemoveProjectRepository(project, id); err != nil {
			return repo, err
		}
		emit(events, domain.EventProject, scope, project)
		repo.HasTrust, repo.SetupTrust = false, ""
		return repo, nil
	})
}
