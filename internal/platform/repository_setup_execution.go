package platform

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

var setupRecheck = domain.Problem{Code: domain.PreconditionFailed, Message: "仓库、工作树或初始化脚本已变化，请在项目设置中重新预览并确认信任"}

type unconfirmedSetup struct {
	process domain.ProcessIdentity
}

func (unconfirmedSetup) Error() string { return domain.ErrSetupUndrained.Message }

type setupRecord struct {
	RepositoryID domain.ID              `json:"repository_id"`
	TreeID       domain.ID              `json:"tree_id"`
	Commit       string                 `json:"commit"`
	SHA256       string                 `json:"sha256"`
	Process      domain.ProcessIdentity `json:"process"`
}

func (record setupRecord) audit(tx domain.Transaction, turn domain.Turn, state string) error {
	id := newID()
	if state == "setup_started" {
		id = domain.ID("setup-" + string(record.TreeID))
	}
	return tx.InsertAudit(domain.AuditEvent{ID: id, Scope: turn.Scope, ActorID: domain.Platform,
		EntityType: "repository_setup", EntityID: turn.ID, Type: state, Payload: auditPayload(record), CreatedAt: now()})
}

func interruptedSetup(r domain.Reader, t *domain.Turn, a domain.Attempt) (bool, error) {
	events, err := r.RepositorySetupEvents(t.Scope, t.ID)
	if err != nil || len(events) == 0 {
		return false, err
	}
	last := events[len(events)-1]
	if len(a.RepositoryWorktrees) != 0 && last.Type == "setup_succeeded" && validSetupReceipts(events, a.RepositoryWorktrees) {
		return false, nil
	}
	var record setupRecord
	if last.ActorID != domain.Platform || json.Unmarshal(last.Payload, &record) != nil {
		return false, domain.PreconditionFailed
	}
	t.Process = record.Process
	return true, nil
}

func (s *Service) checkSetupTarget(ctx context.Context, job run, repositoryID, treeID domain.ID, volume bool) (bool, error) {
	repo, err := view(ctx, s, func(r domain.Reader) (domain.ProjectRepository, error) {
		return r.ProjectRepository(job.turn.ProjectID, repositoryID)
	})
	if err != nil || repo.SetupTrust == "" {
		return false, err
	}
	if _, ok := s.provider.(domain.RepositorySetupRunner); !ok || volume || job.node.ID != s.defaultNode || repo.NodeID != s.defaultNode {
		return false, domain.ErrSetupUnavailable
	}
	if _, err := os.Lstat(filepath.Join(s.cfg.DataDir, "worktrees", string(treeID))); !errors.Is(err, os.ErrNotExist) {
		return false, setupRecheck
	}
	return true, nil
}

func (s *Service) runRepositorySetup(ctx context.Context, job run, repositoryID, treeID domain.ID, tree domain.Worktree) error {
	repo, err := view(ctx, s, func(r domain.Reader) (domain.ProjectRepository, error) {
		return r.ProjectRepository(job.turn.ProjectID, repositoryID)
	})
	if err != nil || repo.SetupTrust == "" {
		return setupRecheck
	}
	runner, ok := s.provider.(domain.RepositorySetupRunner)
	if !ok || job.node.ID != s.defaultNode || repo.NodeID != s.defaultNode || supportsWorktreeVolume(job.node.Transport, job.member.ProviderID) {
		return domain.ErrSetupUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	s.setupCancels.Store(job.turn.ClaimToken, cancel)
	defer s.setupCancels.Delete(job.turn.ClaimToken)
	root, err := localNodeRoot(tree.Path)
	if err != nil || root.Path != tree.Path {
		return setupRecheck
	}
	parent := filepath.Join(s.cfg.DataDir, "worktrees")
	sourceBase := tree.BaseCommit
	if job.continuation != nil {
		sourceBase = job.continuation.SourceHead()
	}
	check := func(r domain.Reader) error {
		return verifySetupLaunch(r, job, repo, treeID, tree, root.ResourceKey)
	}
	script, err := view(ctx, s, func(r domain.Reader) ([]byte, error) {
		if err := check(r); err != nil {
			return nil, err
		}
		return s.trustedRepositorySetup(ctx, r, repo, sourceBase)
	})
	if err != nil || len(script) == 0 {
		return setupRecheck
	}
	record := setupRecord{RepositoryID: repositoryID, TreeID: treeID, Commit: tree.BaseCommit, SHA256: hash(string(script))}
	setup := domain.RepositorySetup{Worktree: tree.Path, RootKey: root.ResourceKey, Source: repo.RootPath, Common: repo.GitCommonPath, Script: script}
	started := false
	err = runner.RunRepositorySetup(ctx, setup, func(process domain.ProcessIdentity, permit func() error) error {
		record.Process = process
		if err := s.update(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
			if err := check(tx); err != nil {
				return err
			}
			return record.audit(tx, job.turn, "setup_started")
		}); err != nil {
			return err
		}
		started = true
		if err := workspacefs.CheckRepositorySetupTree(ctx, repo, parent, treeID, tree, root.ResourceKey, job.continuation); err != nil {
			return setupRecheck
		}
		s.commit.Lock()
		defer s.commit.Unlock()
		if err := s.read(ctx, func(r domain.Reader) error {
			if err := check(r); err != nil {
				return err
			}
			current, err := s.trustedRepositorySetup(ctx, r, repo, sourceBase)
			if err != nil || !bytes.Equal(current, script) {
				return setupRecheck
			}
			checkout, err := workspacefs.ReadRepositorySetup(ctx, tree.Path, root.Identity, tree.BaseCommit, repo.SetupPath)
			if err != nil || !bytes.Equal(checkout, script) {
				return setupRecheck
			}
			return nil
		}); err != nil {
			return err
		}
		return permit()
	})
	if err == nil {
		err = s.read(ctx, check)
		if _, identity, _, rootErr := workspacefs.ResolveRoot(tree.Path); rootErr != nil || identity != root.ResourceKey {
			err = setupRecheck
		}
	}
	if err == nil && job.continuation != nil {
		if restoreErr := job.continuation.RestoreAfterSetup(ctx, repo, parent, treeID, tree, root.ResourceKey); restoreErr != nil {
			err = worktreeContinuationBlocked
		} else {
			err = s.read(ctx, check)
		}
	}
	state := "setup_succeeded"
	if err == domain.ErrSetupUndrained {
		state = "setup_unknown"
	} else if err != nil {
		state = "setup_failed"
	}
	if started {
		saveCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer stop()
		if saveErr := s.update(saveCtx, func(tx domain.Transaction, _ *[]domain.Event) error {
			return record.audit(tx, job.turn, state)
		}); saveErr != nil {
			return unconfirmedSetup{record.Process}
		}
	}
	switch {
	case err == domain.ErrSetupUndrained:
		return unconfirmedSetup{record.Process}
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return domain.Problem{Code: domain.PreconditionFailed, Message: "仓库初始化超时，已停止脚本，模型未启动"}
	case ctx.Err() != nil:
		return domain.Problem{Code: domain.PreconditionFailed, Message: "已取消仓库初始化，模型未启动"}
	}
	return err
}

func verifySetupLaunch(r domain.Reader, job run, repo domain.ProjectRepository, treeID domain.ID, tree domain.Worktree, key string) error {
	current, err := r.ProjectRepository(job.turn.ProjectID, repo.ID)
	if err != nil || current != repo || current.SetupTrust == "" {
		return setupRecheck
	}
	source := repositorySource(repo, job.member.ID)
	if err := verifyWorktreeLaunch(r, job, source); err != nil {
		return err
	}
	if err := checkRunAuthorization(r, job); err != nil {
		return err
	}
	a, err := r.TurnAttempt(job.turn.ID)
	if err != nil || a.ID != job.attempt.ID || a.State != domain.RunStarting || a.CancelRequestedAt != nil ||
		a.Worktree == nil || treeID != job.treeID || tree.State != domain.WorktreeActive {
		return domain.PreconditionFailed
	}
	if job.repository.ID == "" {
		if treeID != a.ID || *a.Worktree != tree {
			return domain.PreconditionFailed
		}
	} else {
		trees := a.RepositoryWorktrees
		if len(trees) == 0 || len(trees) > len(job.repositories) || trees[0].ID != a.ID || trees[0].Worktree == nil || *trees[0].Worktree != *a.Worktree {
			return domain.PreconditionFailed
		}
		current := trees[len(trees)-1]
		if current.ID != treeID || current.RepositoryID != repo.ID || current.Worktree == nil || *current.Worktree != tree ||
			job.repositories[len(trees)-1].repository.ID != repo.ID {
			return domain.PreconditionFailed
		}
	}
	wake, err := r.Wakeup(job.wakeup.ID)
	if err != nil || wake.Scope != job.turn.Scope || wake.MemberID != job.member.ID || wake.AssignmentID != a.AssignmentID ||
		wake.AttemptID != a.ID || wake.TaskID != a.TaskID || wake.State != domain.WakeupClaimed || !wake.UseWorktree || wake.BaseCommit != a.Worktree.BaseCommit {
		return domain.PreconditionFailed
	}
	roots, err := r.TurnExecutionRoots(job.turn.ID)
	if err != nil {
		return err
	}
	bound := func(path, identity string) bool {
		return slices.ContainsFunc(roots, func(root domain.TurnExecutionRoot) bool {
			return root.Scope == job.turn.Scope && root.NodeID == repo.NodeID && root.MemberID == job.member.ID &&
				root.AttemptID == a.ID && root.SourceRootID == repo.ID && root.DelegationID == "" && root.ResolvedRoot == path && root.ResourceKey == identity
		})
	}
	claims, err := r.Claims(job.turn.ID)
	if err != nil || !bound(repo.RootPath, repo.ResourceKey) || !bound(tree.Path, key) || !slices.ContainsFunc(claims, func(c domain.ResourceClaim) bool {
		return c.Scope == job.turn.Scope && c.AttemptID == a.ID && c.NodeID == repo.NodeID && c.MemberID == job.member.ID && c.Key == key
	}) {
		return domain.Forbidden
	}
	return nil
}

func verifyPausedSetup(r domain.Reader, job run, state worktreeReviewState) error {
	a, t := state.attempt, state.turn
	resume := job.wakeup.Reason == "task_resume" || job.wakeup.Reason == "task_input"
	if !resume || a.AssignmentID != job.attempt.AssignmentID || t.CancelRequestedAt == nil ||
		t.AcceptedAt != nil || t.Receipt.AcceptedAt != nil || t.Receipt.Process != (domain.ProcessIdentity{}) ||
		t.Process != (domain.ProcessIdentity{BootID: t.Process.BootID}) || t.Process.BootID != "" && !strings.HasPrefix(t.Process.BootID, gatedLaunchBootPrefix) ||
		state.volume != nil || state.seal.Revision != "" || t.Receipt.NativeWorker != nil || t.Receipt.WorktreeVolumeLease != nil {
		return domain.PreconditionFailed
	}
	events, err := r.RepositorySetupEvents(t.Scope, t.ID)
	if err != nil {
		return err
	}
	trees := a.RepositoryWorktrees
	if len(job.repositories) == 0 {
		trees = []domain.RepositoryWorktree{{ID: job.previousWorktree, RepositoryID: job.worktreeSourceRoot().ID, Worktree: a.Worktree}}
	} else if err := verifyPausedRepositories(r, job, state); err != nil {
		return err
	}
	if !validSetupReceipts(events, trees) || events[len(events)-1].Type != "setup_failed" && len(trees) >= len(job.repositories) {
		return domain.PreconditionFailed
	}
	return nil
}

func validSetupReceipts(events []domain.AuditEvent, trees []domain.RepositoryWorktree) bool {
	if len(events) == 0 || len(events)%2 != 0 || len(events)/2 > len(trees) {
		return false
	}
	next := 0
	for i := 0; i < len(events); i += 2 {
		start, end := events[i], events[i+1]
		var record setupRecord
		if start.ActorID != domain.Platform || end.ActorID != domain.Platform || start.Type != "setup_started" ||
			!bytes.Equal(start.Payload, end.Payload) || json.Unmarshal(start.Payload, &record) != nil ||
			start.ID != domain.ID("setup-"+string(record.TreeID)) || record.Process.PID <= 1 || record.Process.PID != record.Process.PGID ||
			record.Process.BootID == "" || record.Process.StartedAt == "" || len(record.SHA256) != 64 {
			return false
		}
		if _, err := hex.DecodeString(record.SHA256); err != nil {
			return false
		}
		for next < len(trees) && trees[next].ID != record.TreeID {
			next++
		}
		if next == len(trees) || trees[next].RepositoryID != record.RepositoryID || trees[next].Worktree == nil ||
			trees[next].Worktree.BaseCommit != record.Commit || trees[next].Worktree.State != domain.WorktreeActive {
			return false
		}
		next++
		if end.Type != "setup_succeeded" && (end.Type != "setup_failed" || i+2 != len(events) || next != len(trees)) {
			return false
		}
	}
	return true
}

func verifyPausedRepositories(r domain.Reader, job run, state worktreeReviewState) error {
	a, t := state.attempt, state.turn
	trees := a.RepositoryWorktrees
	if job.pausedWorktree != a.ID || len(trees) == 0 || len(trees) > len(job.repositories) || trees[0].ID != a.ID {
		return domain.PreconditionFailed
	}
	roots, err := r.TurnExecutionRoots(t.ID)
	if err != nil {
		return err
	}
	for i, target := range job.repositories {
		source := repositorySource(target.repository, t.MemberID)
		if i >= len(trees) {
			if !slices.ContainsFunc(roots, func(root domain.TurnExecutionRoot) bool {
				return root.Scope == t.Scope && root.AttemptID == a.ID && root.MemberID == t.MemberID && root.NodeID == source.NodeID &&
					root.SourceRootID == source.ID && root.DelegationID == "" && root.ResolvedRoot == source.ResolvedRoot && root.ResourceKey == source.ResourceKey
			}) {
				return domain.Forbidden
			}
			continue
		}
		tree := trees[i]
		if tree.RepositoryID != source.ID || tree.Worktree == nil || tree.Worktree.State != domain.WorktreeActive {
			return domain.PreconditionFailed
		}
		if i == 0 {
			continue
		}
		prior, err := readWorktreeReview(r, a.ProjectID, tree.ID)
		if err != nil || prior.attempt.ID != a.ID || prior.turn.ID != t.ID || prior.repository == nil || prior.repository.ID != source.ID ||
			prior.seal.Revision != "" || prior.application.State != "" || prior.volume != nil {
			return domain.PreconditionFailed
		}
		if err := requireNoPendingWorktreeDiscard(r, a.ProjectID, tree.ID); err != nil {
			return err
		}
		if err := verifyContinuationRoots(r, prior, source); err != nil {
			return err
		}
	}
	return nil
}
