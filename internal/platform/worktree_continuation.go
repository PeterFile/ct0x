package platform

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

var worktreeContinuationBlocked = domain.Problem{Code: domain.PreconditionFailed, Message: "无法核实上一轮的工作树封存、来源或执行回执，已保留原记录并停止本次续做"}

func (s *Service) prepareWorktree(ctx context.Context, job *run, useVolume bool) (*domain.Worktree, error) {
	if job.previousWorktree == "" {
		return s.createWorktree(ctx, *job, useVolume)
	}
	treeID, err := view(ctx, s, func(r domain.Reader) (domain.ID, error) {
		owner, err := r.WorktreeOwner(job.turn.ProjectID, job.previousWorktree)
		if err != nil {
			return "", err
		}
		sync := syncForRepository(owner, job.worktreeSourceRoot().ID)
		if sync.pending {
			return "", syncWorktreePending
		}
		if sync.current != nil {
			return sync.current.TreeID, nil
		}
		return job.previousWorktree, nil
	})
	if err != nil {
		return nil, worktreeContinuationBlocked
	}
	job.previousWorktree = treeID
	unlock := s.guardFiles("worktree:" + string(job.previousWorktree))
	defer unlock()
	state, err := view(ctx, s, func(r domain.Reader) (worktreeReviewState, error) {
		return readContinuationWorktree(r, *job)
	})
	if err != nil {
		return nil, worktreeContinuationBlocked
	}
	if state.application.State == domain.WorktreeApplicationApplied || state.attempt.Worktree.State == domain.WorktreeReleased {
		next, base, err := s.publicationContinuation(ctx, state, job.previousWorktree, workspacefs.WorktreeDiff{})
		if err != nil {
			return nil, err
		}
		if next == nil {
			job.previousWorktree = ""
		} else {
			job.continuation, job.wakeup.BaseCommit, job.previousRevision = next, base, state.seal.Revision
		}
		return s.createWorktree(ctx, *job, useVolume)
	}
	if state.attempt.State == domain.RunNotStarted {
		job.previousWorktree = ""
		return s.createWorktree(ctx, *job, useVolume)
	}
	if (state.volume != nil) != useVolume {
		return nil, worktreeContinuationBlocked
	}
	if state.turn.Receipt.NativeWorker != nil && !supportsNativeScope(job.node.Transport, job.member.ProviderID) {
		return nil, worktreeContinuationBlocked
	}
	var reason string
	_, err = s.visitAttemptWorktree(ctx, state, false, func(preview workspacefs.WorktreePreview, diff workspacefs.WorktreeDiff) error {
		original := preview
		original.Branch = state.seal.Branch
		if worktreeSealFromPreview(state.treeID, original, state.volume) != state.seal {
			return workspacefs.ErrWorktreeReviewChanged
		}
		if state.volume != nil {
			current, err := workspacefs.WorktreeVolumeSourceBranch(ctx, state.root)
			if err != nil {
				return err
			}
			preview.Branch = current
		}
		if preview.Branch != state.seal.Branch {
			branch := func(ref string) string {
				return textExcerpt(strings.ReplaceAll(worktreeBranch(ref), "/", " › "), 120)
			}
			reason = fmt.Sprintf("上一轮 Git 分支为 %s，当前分支为 %s。", branch(state.seal.Branch), branch(preview.Branch))
		} else if next, base, err := s.publicationContinuation(ctx, state, job.previousWorktree, diff); err != nil {
			reason = err.Error()
			return err
		} else if next != nil {
			job.continuation, job.wakeup.BaseCommit = next, base
			return nil
		} else if !preview.Changed {
			return nil
		}
		if head, err := workspacefs.ResolveWorktreeBase(ctx, state.root); err == nil && head != preview.BaseCommit {
			reason += fmt.Sprintf("上一轮 Git 基线为 %.12s，当前项目为 %.12s。", preview.BaseCommit, head)
			_ = diff.VisitThreeWay(ctx, state.root, preview.Branch, func(merged workspacefs.WorktreeThreeWay, _ workspacefs.WorktreeMergeDiff) error {
				if len(merged.Conflicts) > 0 {
					var paths []string
					for _, conflict := range merged.Conflicts[:min(3, len(merged.Conflicts))] {
						paths = append(paths, textExcerpt(strings.ReplaceAll(conflict.Path, "/", " › "), 120))
					}
					reason += fmt.Sprintf("有 %d 处冲突，涉及 %s。", len(merged.Conflicts), strings.Join(paths, "、"))
				}
				return nil
			})
		}
		if reason != "" {
			reason += "已保留原工作树，请核对后再续做。"
			return workspacefs.ErrWorktreeReviewChanged
		}
		next, err := diff.Continuation(s.cfg.DataDir, preview.Branch)
		job.continuation = next
		return err
	})
	if err != nil {
		if reason != "" {
			return nil, domain.Problem{Code: domain.PreconditionFailed, Message: reason}
		}
		return nil, worktreeContinuationBlocked
	}
	tree, err := s.createWorktree(ctx, *job, useVolume)
	if err != nil && (tree != nil || err == setupRecheck || err == domain.ErrSetupUnavailable) {
		return tree, err
	}
	if err != nil || tree == nil {
		return nil, worktreeContinuationBlocked
	}
	job.previousRevision = state.seal.Revision
	return tree, nil
}

func readContinuationWorktree(r domain.Reader, job run) (worktreeReviewState, error) {
	state, err := readWorktreeReview(r, job.turn.ProjectID, job.previousWorktree)
	if err != nil {
		return state, err
	}
	a, t := state.attempt, state.turn
	if !state.current() {
		return state, worktreeContinuationBlocked
	}
	pausedSetup := job.pausedWorktree == a.ID && state.treeID == a.ID && a.State == domain.RunNotStarted &&
		a.Worktree.State == domain.WorktreeActive && state.application.State == ""
	if job.repository.ID != "" && (state.repository == nil || state.repository.ID != job.repository.ID ||
		t.Scope != job.turn.Scope || a.TaskID != job.turn.TaskID || a.TaskRevision != job.attempt.TaskRevision || !pausedSetup && !repositoryReceipt(t.Receipt)) {
		return state, domain.PreconditionFailed
	}
	if err := requireNoPendingWorktreeDiscard(r, a.ProjectID, state.treeID); err != nil {
		return state, err
	}
	if state.application.State == domain.WorktreeApplicationConfirmed {
		return state, domain.PreconditionFailed
	}
	if a.Worktree.State == domain.WorktreeReleased && state.application.State != domain.WorktreeApplicationApplied &&
		job.executor != nil && job.executor.WakeupID == job.wakeup.ID {
		return state, worktreeContinuationBlocked
	}
	if a.Worktree.State == domain.WorktreeReleased || state.application.State == domain.WorktreeApplicationApplied {
		records, err := r.ContinuationPublications(t.Scope, a.TaskID)
		if err != nil || len(records) == 0 {
			return state, err
		}
	}
	interrupted, err := r.InterruptedByPause(a)
	if err != nil {
		return state, err
	}
	if x := job.executor; x != nil && x.WakeupID == job.wakeup.ID {
		if x.AttemptID != a.ID || x.TurnID != t.ID {
			return state, domain.PreconditionFailed
		}
		if err := verifyExecutorSwitch(r, job); err != nil {
			return state, err
		}
		interrupted = true
	}
	continuable := a.State == domain.RunSucceeded && a.CancelRequestedAt == nil && t.CancelRequestedAt == nil ||
		interrupted && t.CancelRequestedAt != nil && (a.State == domain.RunAborted || a.State == domain.RunSucceeded)
	source := job.worktreeSourceRoot()
	if source.ID == "" || source.ResolvedRoot != state.nodeRoot ||
		t.Scope != job.turn.Scope || (a.AssignmentID == job.attempt.AssignmentID && t.MemberID != job.member.ID) ||
		a.ProjectID != t.ProjectID || a.ChannelID != t.ChannelID ||
		a.TaskID != job.turn.TaskID || a.TaskID != t.TaskID || a.TaskRevision != job.attempt.TaskRevision ||
		t.State != a.State || t.Receipt == nil || t.Receipt.State != a.State {
		return state, domain.PreconditionFailed
	}
	if interrupted && a.State == domain.RunNotStarted && a.Worktree.State == domain.WorktreeActive {
		if err := verifyPausedSetup(r, job, state); err != nil {
			return state, err
		}
	} else if !continuable || state.seal.Revision == "" || t.Receipt.FinishedAt == nil || t.AcceptedAt == nil {
		return state, domain.PreconditionFailed
	}
	if err := verifyWorktreeLaunch(r, job, source); err != nil {
		return state, err
	}
	if a.Worktree.State != domain.WorktreeReleased {
		if err := checkWorktreeIdle(r, state); err != nil {
			return state, err
		}
	}
	wake, err := r.Wakeup(t.WakeupID)
	if err != nil || wake.Scope != t.Scope || wake.State != domain.WakeupSettled || wake.AttemptID != a.ID || wake.TaskID != a.TaskID ||
		wake.MemberID != t.MemberID || wake.AssignmentID != a.AssignmentID || wake.DeliveryID != t.DeliveryID {
		return state, domain.PreconditionFailed
	}
	if err := verifyAttemptActor(r, a, wake); err != nil {
		return state, err
	}
	match, err := r.WorktreeContinuationMatches(job.wakeup, a)
	if err != nil || !match {
		return state, domain.PreconditionFailed
	}
	return state, verifyContinuationRoots(r, state, source)
}

func verifyContinuationRoots(r domain.Reader, state worktreeReviewState, source domain.ProjectRoot) error {
	a, t := state.attempt, state.turn
	roots, err := r.TurnExecutionRoots(t.ID)
	if err != nil {
		return err
	}
	bound := func(path, key string) bool {
		return slices.ContainsFunc(roots, func(root domain.TurnExecutionRoot) bool {
			return root.Scope == t.Scope && root.AttemptID == a.ID && root.MemberID == t.MemberID && root.NodeID == source.NodeID &&
				root.SourceRootID == source.ID && root.DelegationID == "" && root.ResolvedRoot == path && root.ResourceKey == key
		})
	}
	if !bound(source.ResolvedRoot, source.ResourceKey) {
		return domain.Forbidden
	}
	if x := state.synced; x != nil {
		if x.RepositoryID != source.ID || state.volume != nil || t.Receipt == nil || t.Receipt.NativeWorker != nil || t.Receipt.WorktreeVolumeLease != nil ||
			state.original == nil || !bound(state.original.Path, x.OriginalKey) || checkWorktreeRoot(state.root, x.SourceKey) != nil {
			return domain.Forbidden
		}
		if a.Worktree.State != domain.WorktreeReleased {
			return checkWorktreeRoot(a.Worktree.Path, x.RootKey)
		}
		return nil
	}
	if a.Worktree.State == domain.WorktreeReleased {
		return nil
	}
	if state.volume != nil {
		if !matchingDarwinAuthor(t, a, *state.volume, t.Receipt) || !bound(a.Worktree.Path, state.volume.ResourceKey) {
			return domain.Forbidden
		}
	} else {
		path, key, _, err := workspacefs.ResolveRoot(a.Worktree.Path)
		if err != nil || path != a.Worktree.Path || !bound(path, key) {
			return domain.Forbidden
		}
		if t.Receipt.NativeWorker != nil {
			worker, err := matchedNativeWorker(r, t, t.Receipt)
			if err != nil || !workerOwnsVerificationSource(worker, path) {
				return domain.Forbidden
			}
			tree, err := r.NativeVerificationTree(t.Scope, a.ID)
			if err != nil || tree.AuthorTurnID != t.ID || tree.AttemptID != a.ID || tree.Seal.Revision != state.seal.Revision {
				return domain.PreconditionFailed
			}
		} else if t.Receipt.WorktreeVolumeLease != nil {
			return domain.PreconditionFailed
		}
	}
	return nil
}
