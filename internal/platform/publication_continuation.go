package platform

import (
	"context"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

var (
	publicationContinuationBlocked = domain.Problem{Code: domain.PreconditionFailed, Message: "无法核实仓库、分支或已发布提交，已保留任务记录和原有变更，请核对本地 Git 并刷新发布状态后再续做"}
	publicationRemoteChanged       = domain.Problem{Code: domain.PreconditionFailed, Message: "无法确认远端分支或 PR 仍与上次发布一致，已保留任务记录和原有变更，请刷新发布状态后再续做"}
)

func publicationBase(p domain.WorktreePublication) (domain.WorktreePublication, bool) {
	if p.PublishedHead == "" || p.RemoteHead != p.PublishedHead || p.PreflightOnly ||
		!(p.PullRequest == 0 && p.PRState == "" || p.PullRequest > 0 && p.PRState == "OPEN") {
		return p, false
	}
	if p.PublishedHead == p.Head {
		return p, p.Status == "succeeded"
	}
	prior := p.PublishedTree
	if p.Status != "failed" || p.Parent != p.PublishedHead || p.SourceHead == "" ||
		prior == nil || prior.AttemptID == "" || prior.Revision == "" {
		return p, false
	}
	p.AttemptID, p.Revision = prior.AttemptID, prior.Revision
	p.Head, p.Parent, p.Tree = p.PublishedHead, prior.Parent, prior.Tree
	return p, true
}

func (s *Service) publicationContinuation(ctx context.Context, state worktreeReviewState, treeID domain.ID, diff workspacefs.WorktreeDiff) (*workspacefs.WorktreeContinuation, string, error) {
	scope, task := state.turn.Scope, state.attempt.TaskID
	records, err := view(ctx, s, func(r domain.Reader) ([]domain.WorktreePublication, error) {
		return r.ContinuationPublications(scope, task)
	})
	if err != nil {
		return nil, "", worktreeContinuationBlocked
	}
	if len(records) == 0 {
		return nil, "", nil
	}
	key, err := workspacefs.WorktreeMergeRepository(ctx, state.root)
	if err != nil {
		return nil, "", publicationContinuationBlocked
	}
	for _, p := range records {
		if p.RepositoryKey != key {
			if p.AttemptID == treeID {
				return nil, "", publicationContinuationBlocked
			}
			continue
		}
		p, ok := publicationBase(p)
		if !ok {
			return nil, "", publicationContinuationBlocked
		}
		if err := s.read(ctx, func(r domain.Reader) error {
			return checkPublicationSource(r, state, treeID, p)
		}); err != nil {
			return nil, "", publicationContinuationBlocked
		}
		git, err := workspacefs.OpenPublicationGit(ctx, s.cfg.DataDir, state.root)
		if err != nil {
			return nil, "", publicationContinuationBlocked
		}
		defer git.Close()
		if _, err := git.VerifiedSource(ctx, p); err != nil {
			return nil, "", publicationContinuationBlocked
		}
		ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		remote, err := readGitHub(ctx, git, p, false)
		if err != nil || !remote.writable || remote.publication.PRState != p.PRState || remote.publication.PullRequest != p.PullRequest ||
			remote.publication.RemoteHead != p.Head {
			return nil, "", publicationRemoteChanged
		}
		current, err := view(ctx, s, func(r domain.Reader) (domain.WorktreePublication, error) {
			return r.WorktreePublication(scope, task, key)
		})
		if err != nil || current.Version != p.Version {
			return nil, "", publicationContinuationBlocked
		}
		next, err := git.Continuation(ctx, s.cfg.DataDir, p, diff)
		if err != nil {
			return nil, "", publicationContinuationBlocked
		}
		return next, p.Head, nil
	}
	return nil, "", nil
}

func checkPublicationSource(r domain.Reader, state worktreeReviewState, treeID domain.ID, p domain.WorktreePublication) error {
	if p.Scope != state.turn.Scope || p.TaskID != state.attempt.TaskID || p.TaskRevision != state.attempt.TaskRevision || p.RepositoryID == "" ||
		p.Branch != "worktree/"+string(p.TaskID) || state.seal.Branch != "refs/heads/"+p.Base {
		return publicationContinuationBlocked
	}
	if p.AttemptID != treeID {
		if state.seal.BaseCommit != p.Head || state.application.State == domain.WorktreeApplicationApplied && state.application.ApplyTree() != p.Tree {
			return publicationContinuationBlocked
		}
		original, err := readWorktreeReview(r, p.ProjectID, p.AttemptID)
		if err != nil || original.root != state.root || original.turn.Scope != p.Scope || original.attempt.TaskID != p.TaskID ||
			original.attempt.TaskRevision != p.TaskRevision || original.seal.Branch != state.seal.Branch {
			return publicationContinuationBlocked
		}
		state = original
	}
	if p.Revision != state.seal.Revision {
		return publicationContinuationBlocked
	}
	if p.Tree != state.seal.Tree || p.Parent != state.seal.BaseCommit {
		app := state.application
		if app.State != domain.WorktreeApplicationApplied || app.Revision != p.Revision || app.ApplyTree() != p.Tree ||
			app.ApplyBase() != p.Parent || app.Commit != p.Head {
			return publicationContinuationBlocked
		}
	}
	return requireActiveScope(r, p.Scope)
}
