package platform

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

func (s *Service) WorktreeThreeWay(ctx context.Context, projectID, attemptID domain.ID, revision string) (domain.WorktreeMergePlan, error) {
	var out domain.WorktreeMergePlan
	err := s.readWorktreeThreeWay(ctx, projectID, attemptID, revision,
		func(_ workspacefs.WorktreePreview, plan domain.WorktreeMergePlan, _ domain.WorktreeMergeBinding, _ workspacefs.WorktreeMergeDiff) error {
			out = plan
			return nil
		})
	return out, err
}

func (s *Service) WorktreeThreeWayDiff(ctx context.Context, projectID, attemptID domain.ID, revision, version, key string, offset int64, digest string) (domain.WorktreeDiffPage, error) {
	var out domain.WorktreeDiffPage
	err := s.readWorktreeThreeWay(ctx, projectID, attemptID, revision,
		func(_ workspacefs.WorktreePreview, plan domain.WorktreeMergePlan, _ domain.WorktreeMergeBinding, diff workspacefs.WorktreeMergeDiff) error {
			if version != plan.Version {
				return workspacefs.ErrWorktreeReviewChanged
			}
			var err error
			out, err = diff.File(key, offset, digest)
			return err
		})
	return out, err
}

func (s *Service) readWorktreeThreeWay(ctx context.Context, projectID, attemptID domain.ID, revision string,
	visit func(workspacefs.WorktreePreview, domain.WorktreeMergePlan, domain.WorktreeMergeBinding, workspacefs.WorktreeMergeDiff) error,
) error {
	unlock := s.guardFiles("worktree:" + string(attemptID))
	defer unlock()
	state, err := view(ctx, s, func(r domain.Reader) (worktreeReviewState, error) {
		return readWorktreeReview(r, projectID, attemptID)
	})
	if err != nil {
		return err
	}
	if state.application.State == domain.WorktreeApplicationConfirmed || state.application.State == domain.WorktreeApplicationApplied {
		return domain.PreconditionFailed
	}
	if revision == "" || state.seal.Revision != revision {
		return worktreeReviewError(workspacefs.ErrWorktreeReviewChanged)
	}
	resourceKey, syncErr := s.checkWorktreeTarget(ctx, state, worktreeSyncSource)
	if syncErr != nil {
		resourceKey, err = s.checkWorktreeApplication(ctx, state)
		if err != nil {
			return err
		}
	}
	return worktreeReviewError(s.visitWorktreeThreeWay(ctx, state, resourceKey, func(preview workspacefs.WorktreePreview, plan domain.WorktreeMergePlan, binding domain.WorktreeMergeBinding, files workspacefs.WorktreeMergeDiff) error {
		if syncErr == nil && state.syncs.pending {
			syncErr = syncWorktreePending
		}
		if syncErr == nil {
			syncErr = requireSyncPlan(plan, plan.Version)
		}
		if syncErr == nil {
			syncErr = s.verifySyncPublication(ctx, state, binding)
		}
		plan.SyncAllowed = syncErr == nil
		if syncErr != nil {
			plan.SyncReason = syncWorktreeUnavailable.Message
			var problem domain.Problem
			if errors.As(syncErr, &problem) && problem.Message != "" {
				plan.SyncReason = problem.Message
			}
		}
		return visit(preview, plan, binding, files)
	}))
}

func (s *Service) visitWorktreeThreeWay(ctx context.Context, state worktreeReviewState, resourceKey string,
	visit func(workspacefs.WorktreePreview, domain.WorktreeMergePlan, domain.WorktreeMergeBinding, workspacefs.WorktreeMergeDiff) error,
) error {
	_, err := s.visitAttemptWorktree(ctx, state, false, func(preview workspacefs.WorktreePreview, diff workspacefs.WorktreeDiff) error {
		if !preview.Changed || worktreeSealFromPreview(state.treeID, preview, state.volume).Revision != state.seal.Revision {
			return workspacefs.ErrWorktreeReviewChanged
		}
		return diff.VisitThreeWay(ctx, state.root, preview.Branch, func(merge workspacefs.WorktreeThreeWay, files workspacefs.WorktreeMergeDiff) error {
			if err := checkWorktreeRoot(state.root, resourceKey); err != nil {
				return err
			}
			version := worktreeMergeVersion(state.seal, resourceKey, merge)
			plan := domain.WorktreeMergePlan{
				Version: version, Branch: worktreeBranch(preview.Branch), BaseCommit: preview.BaseCommit, TargetCommit: merge.Target,
				State: domain.WorktreeMergeReady, Paths: append([]domain.WorktreeMergePath{}, merge.Conflicts...),
			}
			switch {
			case len(merge.Conflicts) > 0:
				plan.State = domain.WorktreeMergeConflict
				plan.Message = "两边改动有冲突。请核对冲突内容，可合入新分支或导出审阅补丁。"
				if merge.Dirty {
					plan.Message = "两边改动有冲突，源工作区也有待处理的本地改动。请核对冲突内容，可合入新分支或导出审阅补丁。"
				}
			case merge.Dirty:
				plan.State = domain.WorktreeMergeDirty
				plan.Message = "源工作区含本地改动或同名文件。可合入新分支或导出审阅补丁，保留本地改动。"
			case merge.Unchanged:
				plan.State = domain.WorktreeMergeUnchanged
				plan.Message = "当前目标版本已包含审阅改动。可合入新分支或导出审阅补丁。"
			}
			binding := domain.WorktreeMergeBinding{Version: version, Parent: merge.Target, Tree: merge.Tree, Repository: merge.Repository}
			return visit(preview, plan, binding, files)
		})
	})
	return err
}

func worktreeMergeVersion(seal domain.WorktreeSeal, resourceKey string, merge workspacefs.WorktreeThreeWay) string {
	return hash(strings.Join([]string{seal.Revision, resourceKey, merge.Repository, seal.Branch, merge.Target, merge.Tree,
		strconv.FormatBool(merge.Dirty), strconv.FormatBool(len(merge.Conflicts) > 0)}, "\x00"))
}

func requireReadyWorktreeMerge(plan domain.WorktreeMergePlan, version string) error {
	if plan.Version != version {
		return workspacefs.ErrWorktreeReviewChanged
	}
	if plan.State != domain.WorktreeMergeReady {
		return domain.Problem{Code: domain.Conflict, Message: plan.Message}
	}
	return nil
}

func (s *Service) confirmThreeWayApplication(ctx context.Context, state worktreeReviewState, resourceKey, version string,
) (workspacefs.WorktreePreview, *domain.WorktreeMergeBinding, error) {
	var preview workspacefs.WorktreePreview
	var binding domain.WorktreeMergeBinding
	err := s.visitWorktreeThreeWay(ctx, state, resourceKey,
		func(value workspacefs.WorktreePreview, plan domain.WorktreeMergePlan, merge domain.WorktreeMergeBinding, _ workspacefs.WorktreeMergeDiff) error {
			preview, binding = value, merge
			return requireReadyWorktreeMerge(plan, version)
		})
	return preview, &binding, worktreeReviewError(err)
}

func (s *Service) prepareThreeWayApplication(ctx context.Context, state worktreeReviewState, application domain.WorktreeApplication) (string, error) {
	var commit string
	err := s.visitWorktreeThreeWay(ctx, state, application.ResourceKey,
		func(preview workspacefs.WorktreePreview, plan domain.WorktreeMergePlan, merge domain.WorktreeMergeBinding, files workspacefs.WorktreeMergeDiff) error {
			if err := requireReadyWorktreeMerge(plan, application.Merge.Version); err != nil {
				return err
			}
			if merge != *application.Merge || preview.Branch != application.Branch ||
				preview.BaseCommit != application.BaseCommit || preview.Tree != application.Tree {
				return workspacefs.ErrWorktreeReviewChanged
			}
			var err error
			commit, err = workspacefs.PrepareThreeWayWorktreeCommit(ctx, state.root, state.treeID, application, files.Promote)
			return err
		})
	if errors.Is(err, workspacefs.ErrWorktreeReviewChanged) || errors.Is(err, domain.Conflict) {
		return commit, errors.Join(workspacefs.ErrWorktreeUnapplied, err)
	}
	return commit, err
}
