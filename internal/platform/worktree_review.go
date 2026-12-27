package platform

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

type worktreeReviewState struct {
	syncs        repositorySync
	synced       *domain.WorktreeSyncRecord
	original     *domain.Worktree
	originalKey  string
	repositoryID domain.ID
	treeID       domain.ID
	repository   *domain.ProjectRepository
	attempt      domain.Attempt
	turn         domain.Turn
	root         string
	nodeRoot     string
	seal         domain.WorktreeSeal
	application  domain.WorktreeApplication
	volume       *domain.WorktreeVolumeRecord
}

func readWorktreeReview(r domain.Reader, projectID, attemptID domain.ID) (worktreeReviewState, error) {
	var state worktreeReviewState
	a, err := r.WorktreeOwner(projectID, attemptID)
	if err != nil {
		return state, err
	}
	state.treeID, state.repositoryID = attemptID, projectID
	originalID := attemptID
	for _, x := range a.WorktreeSyncs {
		if x.TreeID != attemptID {
			continue
		}
		record, err := r.WorktreeSync(projectID, attemptID)
		if err != nil {
			return state, err
		}
		if record.WorktreeSync != x || record.AttemptID != a.ID || record.ChannelID != a.ChannelID || record.TaskID != a.TaskID || record.TaskRevision != a.TaskRevision {
			return state, syncWorktreeUnavailable
		}
		originalID, state.synced = record.OriginalTreeID, &record
		break
	}
	repos, err := r.TaskRepositories(domain.Scope{ProjectID: a.ProjectID, ChannelID: a.ChannelID}, a.TaskID)
	if err != nil {
		return state, err
	}
	if len(repos) > 0 || len(a.RepositoryWorktrees) > 0 {
		if len(a.RepositoryWorktrees) == 0 || a.Worktree == nil || a.RepositoryWorktrees[0].Worktree == nil || *a.RepositoryWorktrees[0].Worktree != *a.Worktree {
			return state, domain.PreconditionFailed
		}
		a.Worktree = nil
		for i, tree := range a.RepositoryWorktrees {
			if tree.ID == originalID && i < len(repos) && tree.RepositoryID == repos[i].ID && (i == 0) == (tree.ID == a.ID) {
				state.repository, state.repositoryID = &repos[i], tree.RepositoryID
				a.Worktree = tree.Worktree
				break
			}
		}
	}
	if a.Worktree == nil || a.TurnID == "" {
		return state, domain.PreconditionFailed
	}
	if state.repository == nil && originalID != a.ID {
		return state, syncWorktreeUnavailable
	}
	state.syncs = syncForRepository(a, state.repositoryID)
	if record := state.synced; record != nil {
		if record.RepositoryID != state.repositoryID {
			return state, syncWorktreeUnavailable
		}
		state.original, a.Worktree = a.Worktree, &record.Worktree
	} else if latest := state.syncs.current; latest != nil {
		record, err := r.WorktreeSync(projectID, latest.TreeID)
		if err != nil {
			return state, err
		}
		if record.OriginalTreeID != attemptID || record.AttemptID != a.ID {
			return state, syncWorktreeUnavailable
		}
		state.originalKey = record.OriginalKey
	}
	state.attempt = a
	state.turn, err = r.Turn(a.TurnID)
	if err != nil {
		return state, err
	}
	p, err := r.Project(projectID)
	if err != nil {
		return state, err
	}
	if state.turn.ProjectID != a.ProjectID || state.turn.ChannelID != a.ChannelID || state.turn.TaskID != a.TaskID {
		return state, domain.Forbidden
	}
	state.nodeRoot = p.RootPath
	if repo := state.repository; repo != nil {
		state.nodeRoot = repo.RootPath
		state.root = repo.RootPath
		if a.Worktree.State == domain.WorktreeActive {
			if err := verifyTaskRepository(r, *repo); err != nil {
				return state, err
			}
			if err := verifyRepositoryTree(r, state); err != nil {
				return state, err
			}
		}
	} else if p.RootPath != "" {
		directory, err := resolveExecutionRoot(r, p.NodeID, p.RootPath)
		if err != nil || directory.Path != p.RootPath || directory.ResourceKey != p.RootResourceKey {
			return state, domain.PreconditionFailed
		}
		state.root = directory.LocalPath
	}
	state.volume, err = readWorktreeVolume(r, state.turn, a.ID)
	if err != nil {
		return state, err
	}
	if (state.repository != nil || state.synced != nil) && state.volume != nil {
		return state, domain.PreconditionFailed
	}
	state.seal, err = r.WorktreeSeal(projectID, attemptID)
	if err != nil {
		return state, err
	}
	if x := state.synced; x != nil && x.Status != domain.WorktreeSyncPending {
		if err := verifySyncHistory(r, *x, state.seal); err != nil {
			return state, err
		}
	}
	state.application, err = r.WorktreeApplication(projectID, attemptID)
	if errors.Is(err, domain.NotFound) {
		err = nil
	}
	return state, err
}

func worktreeApplyRoot(r domain.Reader, state worktreeReviewState) (domain.ProjectRoot, error) {
	var sourceRoot domain.ProjectRoot
	a := state.attempt
	if !state.current() || a.Worktree.State != domain.WorktreeActive || state.seal.Revision == "" {
		return sourceRoot, domain.PreconditionFailed
	}
	if err := requireNoPendingWorktreeDiscard(r, a.ProjectID, state.treeID); err != nil {
		return sourceRoot, err
	}
	scope := state.turn.Scope
	task, err := r.Task(scope, a.TaskID)
	if err != nil {
		return sourceRoot, err
	}
	if err := requireCompletedTaskAttempt(r, task, a, state.turn); err != nil {
		return sourceRoot, err
	}
	if state.turn.Receipt.NativeWorker != nil {
		if _, err := nativeWorktreeSeal(r, state); err != nil {
			return sourceRoot, err
		}
	}
	if state.volume != nil && (state.volume.Fence == "" || state.volume.Snapshot == "" || state.volume.Lease == nil ||
		!sameVolumeLease(state.turn.Receipt.WorktreeVolumeLease, state.volume.Lease)) {
		return sourceRoot, domain.PreconditionFailed
	}
	roots, err := r.TurnExecutionRoots(state.turn.ID)
	if err != nil {
		return sourceRoot, err
	}
	var sources []domain.ProjectRoot
	if state.repository != nil {
		if err := verifyTaskRepository(r, *state.repository); err != nil {
			return sourceRoot, err
		}
		if err := verifyRepositoryTree(r, state); err != nil {
			return sourceRoot, err
		}
		sources = []domain.ProjectRoot{repositorySource(*state.repository, state.turn.MemberID)}
	} else {
		sources, err = taskProjectRoots(r, scope, task, state.turn.MemberID)
		if err != nil {
			return sourceRoot, err
		}
	}
	for _, g := range sources {
		if g.ResolvedRoot != state.nodeRoot || g.MemberID != state.turn.MemberID {
			continue
		}
		if state.synced != nil {
			return g, verifyContinuationRoots(r, state, g)
		}
		for _, root := range roots {
			if root.Scope == scope && root.AttemptID == a.ID && root.MemberID == state.turn.MemberID &&
				root.SourceRootID == g.ID && root.DelegationID == "" && root.NodeID == g.NodeID &&
				root.ResourceKey == g.ResourceKey && root.ResolvedRoot == g.ResolvedRoot {
				return g, nil
			}
		}
	}
	return sourceRoot, domain.Forbidden
}

func worktreeReviewError(err error) error {
	switch {
	case errors.Is(err, workspacefs.ErrWorktreeReconcile):
		return domain.Problem{Code: domain.PreconditionRequired, Message: "合回未取得完整回执，已保留当前状态，请重试对账"}
	case errors.Is(err, workspacefs.ErrWorktreeVolumeBusy), errors.Is(err, workspacefs.ErrWorktreeVolumeUnknown):
		return domain.Problem{Code: domain.PreconditionRequired, Message: "工作树卷终态未确认，已保留当前状态，请对账"}
	case errors.Is(err, workspacefs.ErrWorktreeVolumeChanged):
		return domain.Problem{Code: domain.PreconditionFailed, Message: "工作树卷或审阅版本已变化，记录已保留"}
	case errors.Is(err, workspacefs.ErrWorktreeLFS):
		return domain.Problem{Code: domain.PreconditionFailed, Message: "此工作树包含使用 Git LFS 的文件，无法在工作台内审阅和合回"}
	case errors.Is(err, workspacefs.ErrWorktreeUnapplied):
		return domain.Problem{Code: domain.Conflict, Message: "目标仓库已有变化，合回尚未写入，请核对后重试"}
	case errors.Is(err, workspacefs.ErrWorktreeReviewChanged), errors.Is(err, workspacefs.ErrWorktreeDirty):
		return domain.Problem{Code: domain.Conflict, Message: "工作树或目标分支已变化，请刷新后核对变更"}
	case errors.Is(err, workspacefs.ErrWorktreeSubmodule), errors.Is(err, workspacefs.ErrWorktreeGitOutput):
		return domain.Problem{Code: domain.PreconditionFailed, Message: err.Error()}
	case errors.Is(err, workspacefs.ErrWorktreeFilters):
		return domain.Problem{Code: domain.PreconditionFailed, Message: "此仓库配置了外部 Git 文件过滤器，无法在工作台内审阅并合回"}
	case errors.Is(err, workspacefs.ErrRootChanged):
		return domain.Problem{Code: domain.PreconditionFailed, Message: "工作树路径或 Git 登记已变化，记录已保留"}
	default:
		return err
	}
}

func worktreeRevision(attemptID domain.ID, preview workspacefs.WorktreePreview) string {
	return hash(strings.Join([]string{string(attemptID), preview.Branch, preview.BaseCommit, preview.Tree}, "\x00"))
}

func worktreeSealFromPreview(attemptID domain.ID, preview workspacefs.WorktreePreview, volume *domain.WorktreeVolumeRecord) domain.WorktreeSeal {
	revision := worktreeRevision(attemptID, preview)
	if volume != nil {
		revision = hash(strings.Join([]string{revision, volume.Snapshot, volume.Fence}, "\x00"))
	}
	return domain.WorktreeSeal{Branch: preview.Branch, BaseCommit: preview.BaseCommit, Tree: preview.Tree, Revision: revision}
}

func worktreeBranch(ref string) string {
	return strings.TrimPrefix(ref, "refs/heads/")
}

func (s *Service) previewAttemptWorktree(ctx context.Context, state worktreeReviewState) (workspacefs.WorktreePreview, error) {
	return s.visitAttemptWorktree(ctx, state, false, nil)
}

func (s *Service) visitAttemptWorktree(ctx context.Context, state worktreeReviewState, live bool, visit func(workspacefs.WorktreePreview, workspacefs.WorktreeDiff) error) (workspacefs.WorktreePreview, error) {
	a := state.attempt
	if state.volume != nil {
		return s.visitVolumeWorktree(ctx, a, state.root, *state.volume, live, visit)
	}
	if state.synced != nil && state.synced.Status == domain.WorktreeSyncPending {
		return workspacefs.WorktreePreview{}, syncWorktreePending
	}
	if err := state.checkSyncRoot(ctx, false); err != nil {
		return workspacefs.WorktreePreview{}, err
	}
	return workspacefs.VisitWorktreeDiff(ctx, state.root, filepath.Join(s.cfg.DataDir, "worktrees"), state.treeID, *a.Worktree, visit)
}

func nativeWorktreeSeal(r domain.Reader, state worktreeReviewState) (domain.WorktreeSeal, error) {
	a := state.attempt
	tree, err := r.NativeVerificationTree(state.turn.Scope, a.ID)
	if errors.Is(err, domain.NotFound) {
		return domain.WorktreeSeal{}, nil
	}
	if err != nil {
		return domain.WorktreeSeal{}, err
	}
	if tree.Scope != state.turn.Scope || tree.TaskID != a.TaskID || tree.TaskRevision != a.TaskRevision ||
		tree.AuthorTurnID != state.turn.ID || tree.AttemptID != a.ID || tree.Seal.Revision != state.seal.Revision {
		return domain.WorktreeSeal{}, domain.PreconditionFailed
	}
	return tree.Seal, nil
}

func insertWorktreeSeal(tx domain.Transaction, turn domain.Turn, tree worktreeRun, seal domain.WorktreeSeal) error {
	record := struct {
		domain.WorktreeSeal
		Changed *bool `json:"changed,omitempty"`
	}{WorktreeSeal: seal}
	if tree.repository.ID != "" {
		record.Changed = &tree.changed
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: turn.Scope, ActorID: turn.MemberID, Type: "worktree_seal",
		EntityType: "worktree", EntityID: tree.treeID, Payload: raw, CreatedAt: now()})
}

func (s *Service) WorktreeReview(ctx context.Context, projectID, attemptID domain.ID, q domain.WorktreeReviewQuery) (domain.WorktreeReview, error) {
	var out domain.WorktreeReview
	unlock := s.guardFiles("worktree:" + string(attemptID))
	defer unlock()
	state, err := view(ctx, s, func(r domain.Reader) (worktreeReviewState, error) {
		return readWorktreeReview(r, projectID, attemptID)
	})
	if err != nil {
		return out, err
	}
	if q.Revision != "" && state.application.Revision != "" && state.application.Revision != q.Revision {
		return out, worktreeReviewError(workspacefs.ErrWorktreeReviewChanged)
	}
	if state.application.State == domain.WorktreeApplicationApplied {
		return domain.WorktreeReview{Branch: worktreeBranch(state.application.Branch), Revision: state.application.Revision, Applied: true}, nil
	}
	if state.application.State == domain.WorktreeApplicationConfirmed {
		return domain.WorktreeReview{Branch: worktreeBranch(state.application.Branch), Revision: state.application.Revision,
			ReconcileNeeded: true, ApplyReason: "合回结果待核对。对账将先检查目标分支的实际状态。"}, nil
	}
	if state.attempt.Worktree.State != domain.WorktreeActive {
		return out, domain.PreconditionFailed
	}
	live := liveWorktreeVolume(state)
	preview, err := s.visitAttemptWorktree(ctx, state, live, func(preview workspacefs.WorktreePreview, diff workspacefs.WorktreeDiff) error {
		out.Revision = worktreeSealFromPreview(attemptID, preview, state.volume).Revision
		if q.Revision != "" && q.Revision != out.Revision {
			return workspacefs.ErrWorktreeReviewChanged
		}
		var err error
		out.Files, out.NextFile, err = diff.Files(q.Start)
		return err
	})
	if err != nil {
		return out, worktreeReviewError(err)
	}
	out.Branch = worktreeBranch(preview.Branch)
	if !preview.Changed {
		return out, nil
	}
	if live {
		out.ApplyReason = "当前显示执行中的差异。工作完成且工作树封存后可手动合回"
		return out, nil
	}
	if !state.latestSealed() {
		out.ApplyReason = "这棵工作树已由同步版本替代，可继续查看、导出或单独清理"
		return out, nil
	}
	if state.syncs.pending {
		out.ApplyReason = syncWorktreePending.Message
		return out, nil
	}
	if state.seal.Revision == out.Revision {
		if head, err := workspacefs.ResolveWorktreeBase(ctx, state.root); err == nil && head != preview.BaseCommit {
			_, err = s.checkWorktreeTarget(ctx, state, worktreeSyncSource)
			out.SyncPreview = err == nil
		}
	}
	if state.attempt.State != domain.RunSucceeded {
		out.ApplyReason = "请等本次工作树执行成功后再确认合回"
		return out, nil
	}
	if state.seal.Revision == "" || state.seal.Revision != out.Revision {
		out.ApplyReason = "当前差异与执行结束时的记录不一致，不能合回"
		return out, nil
	}
	_, err = view(ctx, s, func(r domain.Reader) (domain.ProjectRoot, error) {
		return worktreeApplyRoot(r, state)
	})
	if err != nil && !errors.Is(err, domain.PreconditionFailed) && !errors.Is(err, domain.Forbidden) && !errors.Is(err, domain.NotFound) {
		return out, err
	}
	out.ApplyAllowed = err == nil
	if !out.ApplyAllowed {
		out.ApplyReason = "请核对当前负责人、本轮完成记录和项目原目录"
		var problem domain.Problem
		if errors.As(err, &problem) && problem.Message != "" {
			out.ApplyReason = problem.Message
		}
	} else {
		out.CommitMessage, out.CommitAuthor, err = s.worktreeCommitDefaults(ctx, state)
		if err != nil {
			return out, err
		}
		out.CurrentBlocked, err = workspacefs.WorktreeCurrentBlock(ctx, state.root, preview.Branch, preview.BaseCommit)
		if err != nil {
			return out, worktreeReviewError(err)
		}
		suffix := string(attemptID)
		out.SuggestedBranch = "worktree/" + suffix[:min(len(suffix), 12)]
	}
	return out, nil
}

func liveWorktreeVolume(state worktreeReviewState) bool {
	return state.volume != nil && state.volume.Lease != nil && state.volume.Fence == "" && state.turn.State == domain.RunRunning
}

func (s *Service) WorktreeDiffFile(ctx context.Context, projectID, attemptID domain.ID, revision, fileKey string, offset int64, digest string) (domain.WorktreeDiffPage, error) {
	var page domain.WorktreeDiffPage
	err := s.visitReviewedDiff(ctx, projectID, attemptID, revision, func(diff workspacefs.WorktreeDiff) error {
		var err error
		page, err = diff.File(fileKey, offset, digest)
		return err
	})
	return page, err
}

func (s *Service) WriteWorktreePatch(ctx context.Context, projectID, attemptID domain.ID, revision string, out io.Writer) error {
	patch, err := os.CreateTemp(s.cfg.DataDir, ".worktree-*.patch")
	if err != nil {
		return err
	}
	defer patch.Close()
	if err := os.Remove(patch.Name()); err != nil {
		return err
	}
	if err := s.visitReviewedDiff(ctx, projectID, attemptID, revision, func(diff workspacefs.WorktreeDiff) error {
		return diff.WritePatch(patch)
	}); err != nil {
		return err
	}
	if _, err := patch.Seek(0, io.SeekStart); err != nil {
		return err
	}
	_, err = io.Copy(out, patch)
	return err
}

func (s *Service) visitReviewedDiff(ctx context.Context, projectID, attemptID domain.ID, revision string, visit func(workspacefs.WorktreeDiff) error) error {
	unlock := s.guardFiles("worktree:" + string(attemptID))
	defer unlock()
	state, err := view(ctx, s, func(r domain.Reader) (worktreeReviewState, error) {
		return readWorktreeReview(r, projectID, attemptID)
	})
	if err != nil {
		return err
	}
	if state.attempt.Worktree.State != domain.WorktreeActive ||
		state.application.State == domain.WorktreeApplicationConfirmed || state.application.State == domain.WorktreeApplicationApplied {
		return domain.PreconditionFailed
	}
	_, err = s.visitAttemptWorktree(ctx, state, liveWorktreeVolume(state), func(preview workspacefs.WorktreePreview, diff workspacefs.WorktreeDiff) error {
		if worktreeSealFromPreview(attemptID, preview, state.volume).Revision != revision {
			return workspacefs.ErrWorktreeReviewChanged
		}
		return visit(diff)
	})
	return worktreeReviewError(err)
}

func (s *Service) checkWorktreeApplication(ctx context.Context, state worktreeReviewState) (string, error) {
	return s.checkWorktreeTarget(ctx, state, worktreeApplyRoot)
}

func (s *Service) checkWorktreeTarget(ctx context.Context, state worktreeReviewState, target func(domain.Reader, worktreeReviewState) (domain.ProjectRoot, error)) (string, error) {
	sourceRoot, err := view(ctx, s, func(r domain.Reader) (domain.ProjectRoot, error) {
		sourceRoot, err := target(r, state)
		if err != nil {
			return sourceRoot, err
		}
		active, err := r.ActiveTurns()
		if err != nil {
			return sourceRoot, err
		}
		return sourceRoot, rejectOverlappingClaims(r, active, []domain.ProjectRoot{sourceRoot})
	})
	if err != nil {
		return "", err
	}
	node, err := s.executionNode(sourceRoot.NodeID)
	if err != nil {
		return "", err
	}
	root, err := checkedNodeRoot(node.ResolveRoot, sourceRoot.ResolvedRoot, sourceRoot.ResourceKey)
	if err != nil {
		return "", err
	}
	if root.LocalPath != state.root {
		return "", domain.PreconditionFailed
	}
	_, key, _, err := workspacefs.ResolveRoot(state.root)
	return key, err
}

func checkWorktreeRoot(path, expectedKey string) error {
	root, key, _, err := workspacefs.ResolveRoot(path)
	if err != nil || root != path || key != expectedKey {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "目标仓库的物理目录已有变化"}
	}
	return nil
}

func insertWorktreeApplication(tx domain.Transaction, state worktreeReviewState, application domain.WorktreeApplication) error {
	raw, err := json.Marshal(application)
	if err != nil {
		return err
	}
	return tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: state.turn.Scope,
		ActorID: domain.LocalUser, Type: "worktree_application", EntityType: "worktree",
		EntityID: state.treeID, Payload: raw, CreatedAt: now()})
}

func (s *Service) ApplyWorktree(ctx context.Context, projectID, attemptID domain.ID, in domain.WorktreeApplyInput, m domain.Mutation) (domain.WorktreeApplyResult, error) {
	var out domain.WorktreeApplyResult
	record := domain.IdempotencyRecord{Operation: "apply_worktree:" + string(attemptID), ActorID: domain.LocalUser,
		ScopeID: projectID, Key: m.Key, PayloadSHA256: m.PayloadSHA256, CreatedAt: now()}
	in.Message = strings.TrimSpace(strings.ReplaceAll(in.Message, "\r\n", "\n"))
	in.NewBranch = worktreeBranch(strings.TrimSpace(in.NewBranch))
	if !validIdempotency(record) || !validWorktreeApplyInput(in) {
		return out, domain.Invalid
	}
	unlock := s.guardWorktreeMutation(attemptID)
	defer unlock()
	prior, err := view(ctx, s, func(r domain.Reader) (*domain.IdempotencyRecord, error) {
		return r.Idempotency(record)
	})
	if err != nil {
		return out, err
	}
	if prior != nil && len(prior.Result) != 0 {
		err := json.Unmarshal(prior.Result, &out)
		return out, err
	}
	state, err := view(ctx, s, func(r domain.Reader) (worktreeReviewState, error) {
		state, err := readWorktreeReview(r, projectID, attemptID)
		if err != nil {
			return state, err
		}
		return state, requireActiveScope(r, state.turn.Scope)
	})
	if err != nil {
		return out, err
	}
	if !state.current() {
		return out, syncWorktreeUnavailable
	}
	if state.application.State != domain.WorktreeApplicationApplied {
		release, err := s.guardWorktreeRoots(ctx, state.root, state.attempt.Worktree.Path)
		if err != nil {
			return out, err
		}
		defer release()
		if err := state.checkSyncRoot(ctx, false); err != nil {
			return out, err
		}
	}
	if state.application.State == domain.WorktreeApplicationUnapplied {
		if err := dropWorktreeApplication(ctx, state, state.application); err != nil {
			return out, worktreeReviewError(err)
		}
		state.application = domain.WorktreeApplication{}
	}
	application := state.application
	if application.State != "" && !matchesWorktreeApplication(application, in) {
		return out, worktreeReviewError(workspacefs.ErrWorktreeReviewChanged)
	}
	if application.State == "" {
		if state.seal.Revision == "" || state.seal.Revision != in.Revision {
			return out, domain.Problem{Code: domain.Conflict, Message: "当前差异与执行结束时的记录不一致，不能合回"}
		}
		application, err = s.confirmWorktreeApplication(ctx, state, in)
		if err != nil {
			return out, err
		}
	}
	if err := s.update(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
		if _, err := tx.ReserveIdempotency(record); err != nil {
			return err
		}
		if state.application.State == "" {
			return insertWorktreeApplication(tx, state, application)
		}
		return nil
	}); err != nil {
		return out, err
	}
	if application.State != domain.WorktreeApplicationApplied {
		if application.Commit == "" {
			application.Commit, err = s.publishWorktreeCommit(ctx, state, application)
			if err == nil {
				if err := s.update(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
					return insertWorktreeApplication(tx, state, application)
				}); err != nil {
					return out, err
				}
			}
		}
		if err == nil {
			err = s.applyWorktreeCommit(ctx, state, &application)
		}
		if err != nil {
			if errors.Is(err, workspacefs.ErrWorktreeUnapplied) && !errors.Is(err, workspacefs.ErrWorktreeReconcile) {
				application.State = domain.WorktreeApplicationUnapplied
				if saveErr := s.update(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
					return insertWorktreeApplication(tx, state, application)
				}); saveErr != nil {
					return out, saveErr
				}
				if dropErr := dropWorktreeApplication(ctx, state, application); dropErr != nil {
					return out, worktreeReviewError(dropErr)
				}
			}
			return out, worktreeReviewError(err)
		}
	}
	out = domain.WorktreeApplyResult{Branch: worktreeBranch(application.Branch), Applied: true}
	application.State = domain.WorktreeApplicationApplied
	record.Result, err = json.Marshal(out)
	if err != nil {
		return out, err
	}
	err = s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		if state.application.State != domain.WorktreeApplicationApplied {
			if err := insertWorktreeApplication(tx, state, application); err != nil {
				return err
			}
			emit(events, domain.EventTask, state.turn.Scope, state.attempt.TaskID)
		}
		return tx.CompleteIdempotency(record)
	})
	return out, err
}

func dropWorktreeApplication(ctx context.Context, state worktreeReviewState, application domain.WorktreeApplication) error {
	if application.Commit == "" {
		return nil
	}
	if err := checkWorktreeRoot(state.root, application.ResourceKey); err != nil {
		return err
	}
	if application.Merge != nil {
		return workspacefs.DropPreparedThreeWayWorktreeCommit(ctx, state.root, state.treeID, application)
	}
	return workspacefs.DropPreparedWorktreeCommit(ctx, state.root, state.treeID, application.Commit)
}

func (s *Service) confirmWorktreeApplication(ctx context.Context, state worktreeReviewState, in domain.WorktreeApplyInput) (domain.WorktreeApplication, error) {
	var out domain.WorktreeApplication
	resourceKey, err := s.checkWorktreeApplication(ctx, state)
	if err != nil {
		return out, err
	}
	var preview workspacefs.WorktreePreview
	var merge *domain.WorktreeMergeBinding
	if in.Mode == domain.WorktreeApplyThreeWay {
		preview, merge, err = s.confirmThreeWayApplication(ctx, state, resourceKey, in.MergeVersion)
	} else {
		preview, err = s.previewAttemptWorktree(ctx, state)
	}
	if err != nil {
		return out, worktreeReviewError(err)
	}
	if !preview.Changed || in.Revision != worktreeSealFromPreview(state.treeID, preview, state.volume).Revision {
		return out, worktreeReviewError(workspacefs.ErrWorktreeReviewChanged)
	}
	branch, mode := preview.Branch, domain.WorktreeApplyCurrent
	if in.Mode == domain.WorktreeApplyNewBranch {
		branch, mode = "refs/heads/"+in.NewBranch, in.Mode
		if err := workspacefs.CheckNewWorktreeBranch(ctx, state.root, branch); err != nil {
			return out, err
		}
	} else if merge != nil {
		mode = domain.WorktreeApplyThreeWay
	} else {
		reason, err := workspacefs.WorktreeCurrentBlock(ctx, state.root, branch, preview.BaseCommit)
		if err != nil {
			return out, worktreeReviewError(err)
		}
		if reason != "" {
			return out, domain.Problem{Code: domain.Conflict, Message: reason}
		}
	}
	commitInfo, err := s.worktreeCommitInfo(ctx, state, in)
	if err != nil {
		return out, err
	}
	return domain.WorktreeApplication{Branch: branch, BaseCommit: preview.BaseCommit, Tree: preview.Tree,
		Revision: in.Revision, ResourceKey: resourceKey, State: domain.WorktreeApplicationConfirmed, Mode: mode, CommitInfo: &commitInfo, Merge: merge}, nil
}

func (s *Service) publishWorktreeCommit(ctx context.Context, state worktreeReviewState, application domain.WorktreeApplication) (string, error) {
	if err := checkWorktreeRoot(state.root, application.ResourceKey); err != nil {
		return "", errors.Join(workspacefs.ErrWorktreeReconcile, err)
	}
	a := state.attempt
	var commit string
	var err error
	if application.Merge != nil {
		commit, err = workspacefs.FindPreparedThreeWayWorktreeCommit(ctx, state.root, state.treeID, application)
	} else {
		commit, err = workspacefs.FindPreparedWorktreeCommit(ctx, state.root, state.treeID, application.BaseCommit, application.Tree)
	}
	if err != nil {
		return "", errors.Join(workspacefs.ErrWorktreeReconcile, err)
	}
	if resourceKey, err := s.checkWorktreeApplication(ctx, state); err != nil || resourceKey != application.ResourceKey {
		if err == nil || errors.Is(err, domain.Forbidden) || errors.Is(err, domain.PreconditionFailed) || errors.Is(err, domain.NotFound) {
			return commit, errors.Join(workspacefs.ErrWorktreeUnapplied, err)
		}
		return "", err
	}
	if commit != "" {
		if application.CommitInfo != nil {
			if err := workspacefs.CheckPreparedWorktreeCommitInfo(ctx, state.root, commit, *application.CommitInfo); err != nil {
				return "", errors.Join(workspacefs.ErrWorktreeReconcile, err)
			}
		}
		return commit, nil
	}
	if application.CommitInfo == nil {
		return "", workspacefs.ErrWorktreeUnapplied
	}
	if application.Merge != nil {
		commit, err = s.prepareThreeWayApplication(ctx, state, application)
	} else if state.volume != nil {
		commit, err = workspacefs.PrepareWorktreeVolumeCommit(ctx, state.root, s.worktreeVolumesDir(), state.treeID,
			state.volume.Generation, state.volume.Snapshot, application)
	} else {
		dir := filepath.Join(s.cfg.DataDir, "worktrees")
		commit, err = workspacefs.PrepareWorktreeCommit(ctx, state.root, dir, state.treeID, *a.Worktree, application)
	}
	if errors.Is(err, workspacefs.ErrWorktreeReviewChanged) || errors.Is(err, workspacefs.ErrWorktreeDirty) ||
		errors.Is(err, workspacefs.ErrWorktreeFilters) || errors.Is(err, domain.Conflict) {
		return "", errors.Join(workspacefs.ErrWorktreeUnapplied, err)
	}
	return commit, err
}

func (s *Service) applyWorktreeCommit(ctx context.Context, state worktreeReviewState, application *domain.WorktreeApplication) error {
	if err := checkWorktreeRoot(state.root, application.ResourceKey); err != nil {
		return errors.Join(workspacefs.ErrWorktreeReconcile, err)
	}
	if application.Merge != nil {
		repository, err := workspacefs.WorktreeMergeRepository(ctx, state.root)
		if err != nil || repository != application.Merge.Repository {
			return errors.Join(workspacefs.ErrWorktreeReconcile, workspacefs.ErrWorktreeReviewChanged, err)
		}
	}
	if application.Mode != domain.WorktreeApplyNewBranch || application.BranchWriteStarted {
		applied, err := workspacefs.WorktreeCommitApplied(ctx, state.root, application.Branch, application.Commit)
		if err != nil {
			return errors.Join(workspacefs.ErrWorktreeReconcile, err)
		}
		if applied {
			if application.Mode == domain.WorktreeApplyNewBranch {
				return nil
			}
			return workspacefs.CleanupAppliedWorktreeTransaction(ctx, state.root, application.Branch, application.ApplyBase(), application.Commit)
		}
	}
	s.commit.Lock()
	defer s.commit.Unlock()
	if _, err := s.checkWorktreeApplication(ctx, state); err != nil {
		if rootErr := checkWorktreeRoot(state.root, application.ResourceKey); rootErr != nil {
			return errors.Join(workspacefs.ErrWorktreeReconcile, err, rootErr)
		}
		if application.Mode == domain.WorktreeApplyNewBranch {
			return errors.Join(workspacefs.ErrWorktreeReconcile, err)
		}
		unstarted, proofErr := workspacefs.WorktreeApplyUnstarted(ctx, state.root, application.Branch, application.ApplyBase(), application.Commit)
		if unstarted && proofErr == nil {
			return errors.Join(workspacefs.ErrWorktreeUnapplied, err)
		}
		return errors.Join(workspacefs.ErrWorktreeReconcile, err, proofErr)
	}
	if application.Mode == domain.WorktreeApplyNewBranch {
		err := workspacefs.CreateReviewedWorktreeBranch(ctx, state.root, application.Branch, application.Commit, func() error {
			if application.BranchWriteStarted {
				return nil
			}
			pending := *application
			pending.BranchWriteStarted = true
			if err := s.db.Update(ctx, func(tx domain.Transaction) error {
				return insertWorktreeApplication(tx, state, pending)
			}); err != nil {
				return err
			}
			*application = pending
			return nil
		})
		if err == nil {
			return nil
		}
		if !application.BranchWriteStarted {
			return err
		}
		applied, proofErr := workspacefs.WorktreeCommitApplied(ctx, state.root, application.Branch, application.Commit)
		if applied && proofErr == nil {
			return nil
		}
		return errors.Join(workspacefs.ErrWorktreeReconcile, err, proofErr)
	}
	if application.Merge != nil {
		return workspacefs.ApplyThreeWayWorktreeCommit(ctx, state.root, *application)
	}
	return workspacefs.ApplyWorktreeCommit(ctx, state.root, application.Branch, application.BaseCommit, application.Commit)
}

func verifyRepositoryTree(r domain.Reader, state worktreeReviewState) error {
	a, t := state.attempt, state.turn
	source := repositorySource(*state.repository, t.MemberID)
	roots, err := r.TurnExecutionRoots(t.ID)
	if err != nil {
		return err
	}
	originalPath := a.Worktree.Path
	if state.original != nil {
		originalPath = state.original.Path
	}
	var key string
	var bound bool
	for _, root := range roots {
		if root.Scope != t.Scope || root.AttemptID != a.ID || root.MemberID != t.MemberID || root.NodeID != source.NodeID || root.SourceRootID != source.ID || root.DelegationID != "" {
			continue
		}
		if root.ResolvedRoot == source.ResolvedRoot && root.ResourceKey == source.ResourceKey {
			bound = true
		}
		if root.ResolvedRoot == originalPath {
			key = root.ResourceKey
		}
	}
	if !bound {
		return domain.Forbidden
	}
	if x := state.synced; x != nil {
		if key == "" || key != x.OriginalKey || x.RepositoryID != source.ID || x.SourceKey != source.ResourceKey {
			return domain.Forbidden
		}
		key = x.RootKey
		if key == "" && x.Status == domain.WorktreeSyncPending {
			return nil
		}
	}
	if key == "" && a.State == domain.RunNotStarted || a.Worktree.State == domain.WorktreeReleased {
		return nil
	}
	path, actual, _, err := workspacefs.ResolveRoot(a.Worktree.Path)
	if errors.Is(err, os.ErrNotExist) && discardTerminal(a.State) {
		return nil
	}
	if err != nil || key == "" || path != a.Worktree.Path || actual != key {
		return domain.PreconditionFailed
	}
	return nil
}
