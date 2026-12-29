package platform

import (
	"context"
	"errors"
	"slices"
	"strings"

	"agentworkspace/internal/coordination/publication"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/remote"
	"agentworkspace/internal/workspacefs"
)

type publicationPrompt struct {
	publication.Instruction
	taskID     domain.ID
	selected   bool
	targets    []domain.PublicationTarget
	constraint string
}

func (p publicationPrompt) matchesRepository(name string) bool {
	return strings.EqualFold(p.Repository, name) || p.RepositoryAlias != "" && strings.EqualFold(p.RepositoryAlias, name)
}

func (s *Service) messagePublicationPrompt(ctx context.Context, scope domain.Scope, in domain.MessageInput) publicationPrompt {
	instruction := publication.Message(scope, in)
	if instruction.Action != "" && (in.QueueTurnID != "" || in.SteerTurnID != "") {
		in.RecipientMemberIDs = slices.Clone(in.RecipientMemberIDs)
		if err := s.read(ctx, func(r domain.Reader) error {
			_, err := messageTaskTarget(r, scope, &in)
			return err
		}); err != nil {
			instruction.Reason = publicationNoTarget
		}
	}
	return s.taskPublicationPrompt(ctx, scope, followupTask(in.TaskID, in.SubareaID), instruction)
}

func (s *Service) taskPublicationPrompt(ctx context.Context, scope domain.Scope, task domain.ID, instruction publication.Instruction) publicationPrompt {
	var repos []domain.ProjectRepository
	if instruction.Action != "" && instruction.Reason == "" && task != "" {
		var err error
		repos, err = view(ctx, s, func(r domain.Reader) ([]domain.ProjectRepository, error) {
			t, err := r.Task(scope, task)
			if err != nil {
				return nil, err
			}
			frozen, err := r.TaskRepositories(scope, task)
			if err != nil {
				return nil, err
			}
			if len(t.RepositoryIDs) != len(frozen) {
				return nil, publicationChanged
			}
			for i, repo := range frozen {
				if repo.ID != t.RepositoryIDs[i] {
					return nil, publicationChanged
				}
			}
			return frozen, nil
		})
		if err != nil {
			instruction.Reason = publicationStale
		}
	}
	p := s.publicationPrompt(ctx, scope, instruction, repos)
	p.taskID = task
	return p
}

func (s *Service) publicationPrompt(ctx context.Context, scope domain.Scope, instruction publication.Instruction, repos []domain.ProjectRepository) publicationPrompt {
	if remote.DeviceID(ctx) != "" {
		return publicationPrompt{}
	}
	p := publicationPrompt{Instruction: instruction, selected: len(repos) > 0}
	if p.Action == "" || p.Reason != "" {
		return p
	}
	if !p.selected {
		repo, err := view(ctx, s, func(r domain.Reader) (domain.ProjectRepository, error) {
			return r.ProjectRepository(scope.ProjectID, scope.ProjectID)
		})
		if err != nil {
			p.Reason = publicationUnbound
			return p
		}
		repos = []domain.ProjectRepository{repo}
	}
	if p.RepositoryCount != 0 && p.RepositoryCount != len(repos) || p.Repository != "" && p.All {
		p.Reason = "仓库范围与任务选择不符，请明确指定要发布的仓库。"
		return p
	}
	for position, repo := range repos {
		if p.Repository != "" && !p.matchesRepository(repo.Name) {
			continue
		}
		p.targets = append(p.targets, domain.PublicationTarget{Position: position, RepositoryID: repo.ID, Name: repo.Name, RootKey: repo.ResourceKey, NodeID: repo.NodeID})
	}
	if p.Repository != "" && len(p.targets) > 1 {
		p.Reason = "仓库名称有歧义，未自动发布。请用「准确仓名」指定一个仓库。"
		return p
	}
	if p.Repository != "" && len(p.targets) == 0 {
		p.Reason = "指定的仓库与本次任务不符，未自动发布。请核对仓库名称。"
		return p
	}
	for i := range p.targets {
		target := &p.targets[i]
		target.Result = s.capturePublicationTarget(ctx, scope, repos[target.Position], p.selected, target)
		if target.Result != "" {
			continue
		}
		for j := range p.targets[:i] {
			prior := &p.targets[j]
			if strings.EqualFold(prior.Repository, target.Repository) || prior.RepositoryKey == target.RepositoryKey {
				target.Result = "多个仓库对应同一发布目标，未自动发布。请明确指定一个仓库。"
				prior.Result = target.Result
			}
		}
	}
	if !slices.ContainsFunc(p.targets, func(t domain.PublicationTarget) bool { return t.Result == "" }) {
		p.Reason = publicationResults(p.targets)
	}
	return p
}

const publicationUnbound = "本次任务没有绑定可核对的 Git 仓库，未自动发布。"

func (s *Service) capturePublicationTarget(ctx context.Context, scope domain.Scope, repo domain.ProjectRepository, selected bool, target *domain.PublicationTarget) string {
	root, err := view(ctx, s, func(r domain.Reader) (NodeRoot, error) {
		if err := requireActiveScope(r, scope); err != nil {
			return NodeRoot{}, err
		}
		current, err := r.ProjectRepository(scope.ProjectID, repo.ID)
		if err != nil || current.Name != repo.Name || current.NodeID != repo.NodeID || current.ResourceKey != repo.ResourceKey || current.RootPath != repo.RootPath {
			return NodeRoot{}, publicationChanged
		}
		if selected {
			if err := verifyTaskRepository(r, repo); err != nil {
				return NodeRoot{}, err
			}
		}
		target.Revision = current.Revision
		return resolveExecutionRoot(r, repo.NodeID, repo.RootPath)
	})
	if err != nil || root.Path != repo.RootPath || root.ResourceKey == "" || root.ResourceKey != repo.ResourceKey {
		return publicationUnbound
	}
	git, err := workspacefs.OpenPublicationGit(ctx, s.cfg.DataDir, root.LocalPath)
	if err != nil {
		if errors.Is(err, workspacefs.ErrPublicationOrigin) {
			return err.Error()
		}
		return publicationNoTree
	}
	defer git.Close()
	branch, err := git.SourceBranch(ctx)
	if err != nil || publicationText(branch) != branch || !publicationBranch.MatchString(worktreeBranch(branch)) {
		return "无法核对本次发布的目标分支，未自动发布。"
	}
	target.RepositoryKey, target.Repository, target.Branch = git.Key, git.Repository, branch
	return ""
}

func publicationResults(targets []domain.PublicationTarget) string {
	if len(targets) == 1 {
		return targets[0].Result
	}
	var lines []string
	for _, t := range targets {
		if t.Result != "" {
			lines = append(lines, publicationText(t.Name)+"："+t.Result)
		}
	}
	return strings.Join(lines, "\n")
}
