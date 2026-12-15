package platform

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

func (s *Service) Changes(ctx context.Context, scope domain.Scope, q domain.ChangesQuery) (domain.Page[domain.RunChanges], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.RunChanges], error) {
		return r.Changes(scope, q)
	})
}

func (s *Service) ChangeFile(ctx context.Context, project, run domain.ID, key string) (domain.WorktreeDiffPage, error) {
	return view(ctx, s, func(r domain.Reader) (domain.WorktreeDiffPage, error) {
		return r.ChangeFile(project, run, key)
	})
}

func (job run) worktreeSourceGrant() domain.WorkspaceGrant {
	for _, g := range job.grants {
		if g.ResolvedRoot == job.project.RootPath && usableGrant(g, job.member.ID, true) {
			return g
		}
	}
	return domain.WorkspaceGrant{}
}

func (job run) sourceChanges(ctx context.Context) map[string]map[string]bool {
	var existing map[string]map[string]bool
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	for _, g := range job.grants {
		if !usableGrant(g, job.member.ID, true) {
			continue
		}
		root, err := checkedNodeRoot(job.node.ResolveRoot, g.ResolvedRoot, g.ResourceKey)
		if err != nil {
			continue
		}
		var base string
		if job.attempt.Worktree != nil && g.ResolvedRoot == job.project.RootPath {
			base = job.attempt.Worktree.BaseCommit
		} else {
			if _, err := os.Lstat(filepath.Join(root.LocalPath, ".git")); err != nil {
				continue
			}
			base, err = workspacefs.ResolveWorktreeBase(ctx, root.LocalPath)
			if err != nil {
				continue
			}
		}
		paths, err := workspacefs.WorktreeSourceChanges(ctx, root.LocalPath, base)
		if err != nil {
			slog.Warn("未能核对原目录已有变更", "attempt_id", job.attempt.ID)
			continue
		}
		if existing == nil {
			existing = make(map[string]map[string]bool)
		}
		existing[g.ResourceKey] = paths
	}
	return existing
}

func (s *Service) captureWorktreeChanges(ctx context.Context, job run, seal domain.WorktreeSeal, volume volumeCompletion) (domain.WorktreeSeal, domain.RunChanges) {
	var result domain.RunChanges
	source := job.worktreeSourceGrant()
	directory, err := checkedNodeRoot(job.node.ResolveRoot, source.ResolvedRoot, source.ResourceKey)
	if err != nil {
		slog.Warn("原目录身份变化，未记录工作树变更", "attempt_id", job.attempt.ID)
		return seal, result
	}
	state := worktreeReviewState{attempt: job.attempt, root: directory.LocalPath}
	if volume.sealed {
		state.volume = &volume.after
	}
	if deadline, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline.Add(-2*time.Second))
		defer cancel()
	}
	_, err = s.visitAttemptWorktree(ctx, state, false, func(preview workspacefs.WorktreePreview, diff workspacefs.WorktreeDiff) error {
		actual := worktreeSealFromPreview(job.attempt.ID, preview, state.volume)
		if seal.Revision != "" && actual != seal {
			return workspacefs.ErrWorktreeReviewChanged
		}
		seal = actual
		if job.continuation != nil {
			var err error
			diff, err = diff.Since(job.continuation)
			if err != nil {
				return err
			}
		} else if !preview.Changed {
			return nil
		}
		files, partial, err := diff.Changes(job.preexisting[source.ResourceKey])
		if err != nil {
			return err
		}
		result = domain.RunChanges{Scope: job.turn.Scope, RunID: job.turn.ID, AttemptID: job.attempt.ID, MemberID: job.turn.MemberID,
			Source: "worktree", Revision: seal.Revision, Files: files, Partial: partial}
		return nil
	})
	if err != nil {
		slog.Warn("工作树终态差异不可用", "attempt_id", job.attempt.ID, "error", err)
		return seal, domain.RunChanges{}
	}
	return seal, result
}

func (s *Service) observeProject(ctx context.Context, job *run, cwd string) error {
	root, err := checkedNodeRoot(job.node.ResolveRoot, job.project.RootPath, job.project.RootResourceKey)
	if err != nil || root.LocalPath != cwd {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "执行目录与项目工作副本不一致"}
	}
	inventory := workspacefs.NativeInventoryRoot{Path: root.LocalPath, ResourceKey: root.ResourceKey}
	if s.validateNativeInventoryRoots([]workspacefs.NativeInventoryRoot{inventory}) != nil || containsPath(s.cfg.DataDir, cwd) || containsPath(cwd, s.cfg.DataDir) {
		return nil
	}
	if marker, err := os.Lstat(filepath.Join(cwd, ".git")); err == nil && (marker.IsDir() || marker.Mode().IsRegular()) {
		check, cancel := context.WithTimeout(ctx, 2*time.Second)
		paths, err := workspacefs.WorktreeSourceChanges(check, cwd, "")
		cancel()
		if err == nil {
			job.preexisting = map[string]map[string]bool{root.ResourceKey: paths}
		}
	}
	job.projectBefore, err = workspacefs.ObserveProject(ctx, inventory)
	if err != nil {
		slog.Warn("未能采集项目运行前的文件状态", "turn_id", job.turn.ID)
	}
	return nil
}
