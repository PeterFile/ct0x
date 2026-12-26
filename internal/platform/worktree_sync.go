package platform

import (
	"context"
	"errors"
	"path/filepath"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

func currentSyncTree(a domain.Attempt, repository, tree domain.ID) bool {
	for _, x := range a.WorktreeSyncs {
		if x.TreeID == tree {
			return x.RepositoryID == repository && x.Status == domain.WorktreeSyncCurrent
		}
		if x.RepositoryID == repository && x.Status == domain.WorktreeSyncCurrent {
			return false
		}
	}
	return true
}

func worktreeSyncSource(r domain.Reader, state worktreeReviewState, treeID domain.ID) (domain.ProjectRoot, error) {
	var empty domain.ProjectRoot
	a, t := state.attempt, state.turn
	if state.seal.Revision == "" || state.application.State == domain.WorktreeApplicationApplied || state.application.State == domain.WorktreeApplicationConfirmed {
		return empty, syncWorktreeUnavailable
	}
	if err := requireNoPendingWorktreeDiscard(r, a.ProjectID, treeID); err != nil {
		return empty, err
	}
	task, err := r.Task(t.Scope, a.TaskID)
	if err != nil {
		return empty, err
	}
	if err := requireSyncAttempt(r, state, task); err != nil {
		return empty, err
	}
	sources, err := taskProjectRoots(r, t.Scope, task, t.MemberID)
	if err != nil {
		return empty, err
	}
	for _, source := range sources {
		if source.ResolvedRoot != state.nodeRoot || source.MemberID != t.MemberID {
			continue
		}
		if !currentSyncTree(a, source.ID, treeID) {
			return empty, syncWorktreeUnavailable
		}
		return source, verifyContinuationRoots(r, state, source)
	}
	return empty, domain.Forbidden
}

func requireSyncPlan(plan domain.WorktreeMergePlan, version string) error {
	if plan.Version != version {
		return workspacefs.ErrWorktreeReviewChanged
	}
	if plan.BaseCommit == plan.TargetCommit {
		return domain.Problem{Code: domain.Conflict, Message: "当前工作树已使用本地分支的最新提交，无需同步"}
	}
	if plan.State != domain.WorktreeMergeReady && plan.State != domain.WorktreeMergeUnchanged {
		return domain.Problem{Code: domain.Conflict, Message: plan.Message}
	}
	return nil
}

func authorizeSyncCandidate(r domain.Reader, before worktreeReviewState, candidate domain.WorktreeSyncRecord) error {
	state, err := readWorktreeReview(r, candidate.ProjectID, candidate.PreviousTreeID)
	if err != nil {
		return err
	}
	if state.attempt.ID != candidate.AttemptID || state.root != before.root || state.turn.ID != before.turn.ID ||
		state.seal != before.seal || *state.attempt.Worktree != *before.attempt.Worktree || state.application.State != before.application.State {
		return syncWorktreeUnavailable
	}
	root, err := worktreeSyncSource(r, state, candidate.PreviousTreeID)
	if err != nil {
		return err
	}
	if root.ID != candidate.RepositoryID || checkWorktreeRoot(state.root, candidate.SourceKey) != nil ||
		checkWorktreeRoot(state.attempt.Worktree.Path, candidate.PreviousKey) != nil {
		return syncWorktreeUnavailable
	}
	return checkSyncPublication(r, candidate.Scope, candidate.TaskID, candidate.Merge)
}

func (s *Service) materializeWorktreeSync(ctx context.Context, state worktreeReviewState, candidate domain.WorktreeSyncRecord, idem domain.IdempotencyRecord) (domain.WorktreeSyncResult, error) {
	var empty domain.WorktreeSyncResult
	parent, _, _, err := workspacefs.ResolveRoot(s.discardWorktreesDir())
	if err != nil {
		return empty, worktreeReviewError(err)
	}
	version := candidate.Merge.Version
	var seal domain.WorktreeSeal
	err = s.visitWorktreeThreeWay(ctx, state, candidate.SourceKey, func(_ workspacefs.WorktreePreview, plan domain.WorktreeMergePlan, merge domain.WorktreeMergeBinding, files workspacefs.WorktreeMergeDiff) error {
		if err := requireSyncPlan(plan, version); err != nil {
			return err
		}
		candidate.Merge, candidate.TargetCommit = merge, merge.Parent
		candidate.Worktree = domain.Worktree{Path: filepath.Join(parent, string(candidate.TreeID)), BaseCommit: merge.Parent, State: domain.WorktreeActive}
		if err := s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
			if err := authorizeSyncCandidate(tx, state, candidate); err != nil {
				return err
			}
			return reserveWorktreeSync(tx, events, &candidate, idem)
		}); err != nil {
			return err
		}
		preview, err := files.Sync(parent, candidate.TreeID, candidate.Worktree, candidate.RootKey, func(key string) error {
			candidate.RootKey = key
			return s.update(context.WithoutCancel(ctx), func(tx domain.Transaction, _ *[]domain.Event) error {
				return tx.BindWorktreeSync(candidate.ProjectID, candidate.TreeID, key)
			})
		})
		if err != nil {
			return err
		}
		seal = worktreeSealFromPreview(candidate.TreeID, preview, nil)
		return nil
	})
	if err != nil {
		return empty, worktreeReviewError(err)
	}
	err = s.visitWorktreeThreeWay(ctx, state, candidate.SourceKey, func(_ workspacefs.WorktreePreview, plan domain.WorktreeMergePlan, merge domain.WorktreeMergeBinding, files workspacefs.WorktreeMergeDiff) error {
		if merge != candidate.Merge || requireSyncPlan(plan, version) != nil {
			return workspacefs.ErrWorktreeReviewChanged
		}
		check, err := files.Sync(parent, candidate.TreeID, candidate.Worktree, candidate.RootKey, nil)
		if err != nil || worktreeSealFromPreview(candidate.TreeID, check, nil) != seal {
			return errors.Join(workspacefs.ErrWorktreeReviewChanged, err)
		}
		return s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
			if err := authorizeSyncCandidate(tx, state, candidate); err != nil {
				return err
			}
			if err := checkWorktreeRoot(candidate.Worktree.Path, candidate.RootKey); err != nil {
				return err
			}
			return saveWorktreeSync(tx, events, candidate, seal, idem)
		})
	})
	if err != nil {
		return empty, worktreeReviewError(err)
	}
	result := candidate.WorktreeSyncResult
	result.Revision = seal.Revision
	return result, nil
}
