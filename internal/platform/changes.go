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

func (job run) worktreeSourceRoot() domain.ProjectRoot {
	for _, g := range job.sources {
		if g.MemberID == job.member.ID && (job.repository.ID != "" && g.ID == job.repository.ID || job.repository.ID == "" && g.ResolvedRoot == job.project.RootPath) {
			return g
		}
	}
	return domain.ProjectRoot{}
}

func (job run) sourceChanges(ctx context.Context) map[string]bool {
	source := job.worktreeSourceRoot()
	root, err := checkedNodeRoot(job.node.ResolveRoot, source.ResolvedRoot, source.ResourceKey)
	if err != nil {
		return nil
	}
	var base string
	if tree := job.attempt.Worktree; tree != nil {
		base = tree.BaseCommit
		if job.continuation != nil {
			base = job.continuation.SourceHead()
		}
	} else if marker, err := os.Lstat(filepath.Join(root.LocalPath, ".git")); err != nil || !(marker.IsDir() || marker.Mode().IsRegular()) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	paths, err := workspacefs.WorktreeSourceChanges(ctx, root.LocalPath, base)
	if err != nil {
		slog.Warn("未能核对原目录已有变更", "turn_id", job.turn.ID)
		return nil
	}
	return paths
}

func (s *Service) captureWorktreeChanges(ctx context.Context, job *run, seal domain.WorktreeSeal, volume volumeCompletion) (domain.WorktreeSeal, domain.RunChanges) {
	var result domain.RunChanges
	source := job.worktreeSourceRoot()
	directory, err := checkedNodeRoot(job.node.ResolveRoot, source.ResolvedRoot, source.ResourceKey)
	if err != nil {
		slog.Warn("原目录身份变化，未记录工作树变更", "attempt_id", job.attempt.ID)
		return seal, result
	}
	state := worktreeReviewState{attempt: job.attempt, treeID: job.treeID, root: directory.LocalPath}
	if volume.sealed {
		state.volume = &volume.after
	}
	if deadline, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline.Add(-2*time.Second))
		defer cancel()
	}
	before := len(job.artifacts.versions)
	_, err = s.visitAttemptWorktree(ctx, state, false, func(preview workspacefs.WorktreePreview, diff workspacefs.WorktreeDiff) error {
		actual := worktreeSealFromPreview(job.treeID, preview, state.volume)
		if seal.Revision != "" && actual != seal {
			return workspacefs.ErrWorktreeReviewChanged
		}
		seal = actual
		job.changed = preview.Changed
		if job.continuation != nil {
			var err error
			diff, err = diff.Since(job.continuation)
			if err != nil {
				return err
			}
		} else if !preview.Changed {
			return nil
		}
		files, partial, err := diff.Changes(job.preexisting)
		if err != nil {
			return err
		}
		job.artifacts.worktree(*job, diff, files)
		result = domain.RunChanges{Scope: job.turn.Scope, RunID: job.turn.ID, AttemptID: job.attempt.ID, MemberID: job.turn.MemberID,
			Source: "worktree", Revision: seal.Revision, Files: files, Partial: partial}
		return nil
	})
	if err != nil {
		job.artifacts.versions = job.artifacts.versions[:before]
		slog.Warn("工作树终态差异不可用", "attempt_id", job.attempt.ID, "error", err)
		if job.repository.ID != "" {
			return domain.WorktreeSeal{}, domain.RunChanges{}
		}
		return seal, domain.RunChanges{}
	}
	return seal, result
}

func (s *Service) observeProject(ctx context.Context, job *run, cwd string) error {
	source := job.worktreeSourceRoot()
	root, err := checkedNodeRoot(job.node.ResolveRoot, source.ResolvedRoot, source.ResourceKey)
	if err != nil || root.LocalPath != cwd {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "执行目录与项目工作副本不一致"}
	}
	if err := job.gitCommon.verify(cwd); err != nil {
		return err
	}
	inventory := workspacefs.NativeInventoryRoot{Path: root.LocalPath, ResourceKey: root.ResourceKey}
	if s.validateNativeInventoryRoots([]workspacefs.NativeInventoryRoot{inventory}) != nil || containsPath(s.cfg.DataDir, cwd) || containsPath(cwd, s.cfg.DataDir) {
		return nil
	}
	job.projectBefore, err = workspacefs.ObserveProject(ctx, inventory)
	if err != nil {
		slog.Warn("未能采集项目运行前的文件状态", "turn_id", job.turn.ID)
	}
	return nil
}

func (s *Service) observeManagedProject(ctx context.Context, job *run, cwd string) error {
	if cwd == "" || job.project.RootPath != "" || job.node.ID != s.defaultNode {
		return nil
	}
	root, err := localNodeRoot(cwd)
	if err != nil || root.LocalPath != cwd {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "托管项目目录的物理位置已变化"}
	}
	inventory := workspacefs.NativeInventoryRoot{Path: root.LocalPath, ResourceKey: root.ResourceKey}
	if s.validateProjectInventory(job.project, inventory) != nil {
		return nil
	}
	job.projectBefore, err = workspacefs.ObserveProject(ctx, inventory)
	if err != nil {
		slog.Warn("未能采集托管项目运行前的文件状态", "turn_id", job.turn.ID)
	}
	return nil
}
