package platform

import (
	"context"
	"errors"
	"os"

	"agentworkspace/internal/domain"
)

func (s *Service) guardWorktreeMutation(id domain.ID) func() {
	unlock := s.guardFiles("worktree:" + string(id))
	s.workspaceAdmission.RLock()
	return func() {
		s.workspaceAdmission.RUnlock()
		unlock()
	}
}

func (s *Service) repositoryRoots(source string) ([]domain.TurnExecutionRoot, error) {
	root, err := localNodeRoot(source)
	if err != nil {
		return nil, worktreeReviewError(err)
	}
	common := projectGitDirectory(root.Path)
	if common.err != nil {
		return nil, domain.Problem{Code: domain.PreconditionFailed, Message: "无法核对 Git 共享目录，已保留工作树"}
	}
	return common.claim([]domain.TurnExecutionRoot{{
		NodeID: s.defaultNode, ResolvedRoot: root.Path, ResourceKey: root.ResourceKey,
	}}), nil
}

func (s *Service) checkWorktreeClaims(r domain.Reader, sources []domain.ProjectRoot) error {
	if len(s.worktreeClaims) == 0 {
		return nil
	}
	for _, source := range sources {
		root, err := checkedProjectRoot(r, source)
		if err != nil {
			return err
		}
		roots, err := s.repositoryRoots(root.LocalPath)
		if err != nil {
			return err
		}
		for _, held := range s.worktreeClaims {
			if err := rejectOverlappingRoots(r, roots, held); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) guardWorktreeRoots(ctx context.Context, source, path string) (func(), error) {
	for {
		roots, err := s.repositoryRoots(source)
		if err != nil {
			return nil, err
		}
		tree, err := localNodeRoot(path)
		if err == nil {
			roots = append(roots, domain.TurnExecutionRoot{
				NodeID: s.defaultNode, ResolvedRoot: tree.Path, ResourceKey: tree.ResourceKey,
			})
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, worktreeReviewError(err)
		}
		s.commit.Lock()
		var wait <-chan struct{}
		err = s.read(ctx, func(r domain.Reader) error {
			for done, held := range s.worktreeClaims {
				if err := rejectOverlappingRoots(r, roots, held); err != nil {
					wait = done
					return nil
				}
			}
			return rejectOverlappingExecutionRoots(r, roots)
		})
		if err != nil {
			s.commit.Unlock()
			return nil, err
		}
		if wait == nil {
			done := make(chan struct{})
			s.worktreeClaims[done] = roots
			s.commit.Unlock()
			return func() {
				s.commit.Lock()
				delete(s.worktreeClaims, done)
				close(done)
				s.commit.Unlock()
				s.wakeScheduler()
			}, nil
		}
		s.commit.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}
