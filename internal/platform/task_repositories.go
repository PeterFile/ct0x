package platform

import (
	"context"
	"errors"

	"agentworkspace/internal/domain"
)

func (s *Service) selectTaskRepositories(ctx context.Context, scope domain.Scope, ids []domain.ID) ([]domain.ProjectRepository, error) {
	if ids == nil {
		return nil, nil
	}
	if len(ids) == 0 {
		return nil, domain.Problem{Code: domain.Invalid, Message: "请至少选择一个仓库"}
	}
	var selected []domain.ProjectRepository
	for _, id := range ids {
		repo, err := view(ctx, s, func(r domain.Reader) (domain.ProjectRepository, error) {
			return r.ProjectRepository(scope.ProjectID, id)
		})
		if errors.Is(err, domain.NotFound) {
			return nil, domain.Problem{Code: domain.Invalid, Message: "请选择本项目已绑定的仓库"}
		}
		if err != nil {
			return nil, err
		}
		if repo.NodeID != s.defaultNode {
			return nil, repositoryNode
		}
		if repo.GitCommonKey == "" {
			if _, err := s.inspectRepository(ctx, &repo); err != nil {
				return nil, err
			}
		}
		for _, other := range selected {
			if repo.ID == other.ID {
				return nil, domain.Problem{Code: domain.Invalid, Message: "同一仓库只能选择一次"}
			}
			if repositoriesOverlap(repo, other) {
				return nil, repositoryOverlap
			}
		}
		selected = append(selected, repo)
	}
	return selected, nil
}

func repositorySource(repo domain.ProjectRepository, member domain.ID) domain.ProjectRoot {
	return domain.ProjectRoot{ID: repo.ID, NodeID: repo.NodeID, ResolvedRoot: repo.RootPath, ResourceKey: repo.ResourceKey, MemberID: member}
}

func verifyTaskRepository(r domain.Reader, repo domain.ProjectRepository) error {
	current, err := r.ProjectRepository(repo.ProjectID, repo.ID)
	if err != nil || current.NodeID != repo.NodeID || current.RootPath != repo.RootPath || current.ResourceKey != repo.ResourceKey ||
		(current.GitCommonKey != "" && (current.GitCommonKey != repo.GitCommonKey || current.GitCommonPath != repo.GitCommonPath)) {
		return repositoryChanged
	}
	root, err := checkedProjectRoot(r, repositorySource(repo, ""))
	if err != nil {
		return repositoryChanged
	}
	common := projectGitDirectory(root.LocalPath)
	if common.err != nil || common.key != repo.GitCommonKey || common.path != repo.GitCommonPath {
		return repositoryChanged
	}
	return nil
}

func selectedTaskSources(r domain.Reader, task domain.Task, member domain.ID) ([]domain.ProjectRoot, error) {
	scope := domain.Scope{ProjectID: task.ProjectID, ChannelID: task.ChannelID}
	repos, err := r.TaskRepositories(scope, task.ID)
	if err != nil {
		return nil, err
	}
	if len(repos) != len(task.RepositoryIDs) || len(repos) == 0 {
		return nil, repositoryChanged
	}
	sources := make([]domain.ProjectRoot, len(repos))
	for i, repo := range repos {
		if repo.ID != task.RepositoryIDs[i] {
			return nil, repositoryChanged
		}
		if err := verifyTaskRepository(r, repo); err != nil {
			return nil, err
		}
		sources[i] = repositorySource(repo, member)
	}
	return sources, nil
}
