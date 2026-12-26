package platform

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

func (s *Service) SyncWorktree(ctx context.Context, project, treeID domain.ID, input domain.WorktreeSyncInput, m domain.Mutation) (domain.WorktreeSyncResult, error) {
	var empty domain.WorktreeSyncResult
	idem := domain.IdempotencyRecord{Operation: "sync_worktree:" + string(treeID), ActorID: domain.LocalUser, ScopeID: project,
		Key: m.Key, PayloadSHA256: m.PayloadSHA256, CreatedAt: now(), RecordID: newID()}
	if !validIdempotency(idem) || !validWorktreeApplyInput(domain.WorktreeApplyInput{Revision: input.Revision, Mode: domain.WorktreeApplyThreeWay, MergeVersion: input.MergeVersion}) {
		return empty, domain.Invalid
	}
	unlock := s.guardFiles("worktree:" + string(treeID))
	defer unlock()
	prior, err := view(ctx, s, func(r domain.Reader) (*domain.IdempotencyRecord, error) { return r.Idempotency(idem) })
	if err != nil {
		return empty, err
	}
	if prior != nil {
		if len(prior.Result) != 0 {
			var result domain.WorktreeSyncResult
			err := json.Unmarshal(prior.Result, &result)
			return result, err
		}
		idem = *prior
	}
	if idem.RecordID == "" || idem.RecordID == treeID {
		return empty, syncWorktreeUnavailable
	}
	release := s.guardWorktreeMutation(idem.RecordID)
	defer release()
	state, err := view(ctx, s, func(r domain.Reader) (worktreeReviewState, error) {
		current, err := readWorktreeReview(r, project, treeID)
		if err != nil {
			return current, err
		}
		if current.seal.Revision != input.Revision {
			return current, worktreeReviewError(workspacefs.ErrWorktreeReviewChanged)
		}
		_, err = worktreeSyncSource(r, current)
		return current, err
	})
	if err != nil {
		return empty, err
	}
	roots, err := s.guardWorktreeRoots(ctx, state.root, state.attempt.Worktree.Path)
	if err != nil {
		return empty, err
	}
	defer roots()
	_, sourceKey, _, err := workspacefs.ResolveRoot(state.root)
	if err != nil {
		return empty, worktreeReviewError(err)
	}
	_, previousKey, _, err := workspacefs.ResolveRoot(state.attempt.Worktree.Path)
	if err != nil {
		return empty, worktreeReviewError(err)
	}
	candidate := domain.WorktreeSyncRecord{
		Scope: state.turn.Scope, TaskID: state.attempt.TaskID, TaskRevision: state.attempt.TaskRevision,
		WorktreeSync: domain.WorktreeSync{
			WorktreeSyncResult: domain.WorktreeSyncResult{AttemptID: state.attempt.ID, RepositoryID: state.repositoryID, PreviousTreeID: treeID, TreeID: idem.RecordID},
			Status:             domain.WorktreeSyncPending,
		},
		OriginalTreeID: treeID, OriginalKey: previousKey, PreviousKey: previousKey, PreviousRevision: input.Revision, SourceKey: sourceKey,
		Merge: domain.WorktreeMergeBinding{Version: input.MergeVersion},
	}
	if record := state.synced; record != nil {
		candidate.OriginalTreeID, candidate.OriginalKey = record.OriginalTreeID, record.OriginalKey
	}
	return s.materializeWorktreeSync(ctx, state, candidate, idem)
}

func currentSync(a domain.Attempt, repository domain.ID) *domain.WorktreeSync {
	for i := range a.WorktreeSyncs {
		x := &a.WorktreeSyncs[i]
		if x.RepositoryID == repository && x.Status == domain.WorktreeSyncCurrent {
			return x
		}
	}
	return nil
}

func worktreeSyncSource(r domain.Reader, state worktreeReviewState) (domain.ProjectRoot, error) {
	var empty domain.ProjectRoot
	a, t := state.attempt, state.turn
	if state.seal.Revision == "" || state.application.State == domain.WorktreeApplicationApplied || state.application.State == domain.WorktreeApplicationConfirmed {
		return empty, syncWorktreeUnavailable
	}
	if err := requireNoPendingWorktreeDiscard(r, a.ProjectID, state.treeID); err != nil {
		return empty, err
	}
	task, err := r.Task(t.Scope, a.TaskID)
	if err != nil {
		return empty, err
	}
	if err := requireSyncAttempt(r, state, task); err != nil {
		return empty, err
	}
	if !state.current() {
		return empty, syncWorktreeUnavailable
	}
	if repo := state.repository; repo != nil {
		if !repositoryReceipt(t.Receipt) {
			return empty, syncWorktreeUnavailable
		}
		if err := verifyTaskRepository(r, *repo); err != nil {
			return empty, err
		}
		source := repositorySource(*repo, t.MemberID)
		return source, verifyContinuationRoots(r, state, source)
	}
	sources, err := taskProjectRoots(r, t.Scope, task, t.MemberID)
	if err != nil {
		return empty, err
	}
	for _, source := range sources {
		if source.ResolvedRoot != state.nodeRoot || source.MemberID != t.MemberID {
			continue
		}
		if source.ID != state.repositoryID {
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
	switch plan.State {
	case domain.WorktreeMergeReady, domain.WorktreeMergeUnchanged:
		return nil
	case domain.WorktreeMergeDirty:
		return domain.Problem{Code: domain.Conflict, Message: "源工作区有本地改动或同名文件，请处理后重新核对同步版本"}
	case domain.WorktreeMergeConflict:
		return domain.Problem{Code: domain.Conflict, Message: "工作树与本地分支的改动有冲突，无法同步。原工作树已保留"}
	default:
		return syncWorktreeUnavailable
	}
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
	root, err := worktreeSyncSource(r, state)
	if err != nil {
		return err
	}
	if root.ID != candidate.RepositoryID || checkWorktreeRoot(state.root, candidate.SourceKey) != nil ||
		checkWorktreeRoot(state.attempt.Worktree.Path, candidate.PreviousKey) != nil {
		return syncWorktreeUnavailable
	}
	_, err = readSyncPublication(r, candidate.Scope, candidate.TaskID, candidate.Merge)
	return err
}

func (s *Service) materializeWorktreeSync(ctx context.Context, state worktreeReviewState, candidate domain.WorktreeSyncRecord, idem domain.IdempotencyRecord) (domain.WorktreeSyncResult, error) {
	var empty domain.WorktreeSyncResult
	parent, _, _, err := workspacefs.ResolveRoot(s.discardWorktreesDir())
	if err != nil {
		return empty, worktreeReviewError(err)
	}
	version := candidate.Merge.Version
	var seal domain.WorktreeSeal
	var verifyInputs func() error
	err = s.visitWorktreeThreeWay(ctx, state, candidate.SourceKey, func(_ workspacefs.WorktreePreview, plan domain.WorktreeMergePlan, merge domain.WorktreeMergeBinding, files workspacefs.WorktreeMergeDiff) error {
		if err := requireSyncPlan(plan, version); err != nil {
			return err
		}
		if err := s.verifySyncPublication(ctx, state, merge); err != nil {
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
		if state.application.State == domain.WorktreeApplicationUnapplied {
			if err := dropWorktreeApplication(ctx, state, state.application); err != nil {
				return err
			}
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
		verifyInputs, err = files.SyncInputs(candidate.TaskID, state.attempt.Worktree.Path, candidate.Worktree.Path)
		return err
	})
	if err != nil {
		return empty, worktreeReviewError(err)
	}
	err = s.visitWorktreeThreeWay(ctx, state, candidate.SourceKey, func(_ workspacefs.WorktreePreview, plan domain.WorktreeMergePlan, merge domain.WorktreeMergeBinding, files workspacefs.WorktreeMergeDiff) error {
		if merge != candidate.Merge || requireSyncPlan(plan, version) != nil {
			return workspacefs.ErrWorktreeReviewChanged
		}
		if err := s.verifySyncPublication(ctx, state, merge); err != nil {
			return err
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
			if err := verifyInputs(); err != nil {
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
