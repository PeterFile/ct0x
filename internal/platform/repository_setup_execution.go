package platform

import (
	"bytes"
	"context"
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

func interruptedSetup(r domain.Reader, t *domain.Turn) (bool, error) {
	events, err := r.RepositorySetupEvents(t.Scope, t.ID)
	if err != nil || len(events) == 0 {
		return false, err
	}
	last := events[len(events)-1]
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
		sourceBase, err = workspacefs.ResolveWorktreeBase(ctx, repo.RootPath)
		if err != nil {
			return setupRecheck
		}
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
	source := domain.ProjectRoot{ID: repo.ID, NodeID: repo.NodeID, MemberID: job.member.ID, ResolvedRoot: repo.RootPath, ResourceKey: repo.ResourceKey}
	if err := verifyWorktreeLaunch(r, job, source); err != nil {
		return err
	}
	if err := checkRunAuthorization(r, job); err != nil {
		return err
	}
	a, err := r.TurnAttempt(job.turn.ID)
	if err != nil || a.ID != job.attempt.ID || a.State != domain.RunStarting || a.CancelRequestedAt != nil ||
		treeID != a.ID || a.Worktree == nil || *a.Worktree != tree {
		return domain.PreconditionFailed
	}
	wake, err := r.Wakeup(job.wakeup.ID)
	if err != nil || wake.Scope != job.turn.Scope || wake.MemberID != job.member.ID || wake.AssignmentID != a.AssignmentID ||
		wake.AttemptID != a.ID || wake.TaskID != a.TaskID || wake.State != domain.WakeupClaimed || !wake.UseWorktree || wake.BaseCommit != tree.BaseCommit {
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
	var record setupRecord
	if len(events) != 2 || events[0].ActorID != domain.Platform || events[1].ActorID != domain.Platform ||
		events[0].Type != "setup_started" || events[1].Type != "setup_failed" || !bytes.Equal(events[0].Payload, events[1].Payload) ||
		json.Unmarshal(events[0].Payload, &record) != nil || record.RepositoryID != job.worktreeSourceRoot().ID ||
		record.TreeID != job.previousWorktree || record.Commit != a.Worktree.BaseCommit ||
		record.Process.PID <= 1 || record.Process.PID != record.Process.PGID || record.Process.BootID == "" || record.Process.StartedAt == "" {
		return domain.PreconditionFailed
	}
	return nil
}
