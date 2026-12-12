package platform

import (
	"cmp"
	"context"
	"path/filepath"
	"slices"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

func (s *Service) nativeExecutionScope(ctx context.Context, job run) (*domain.NativeExecutionScope, error) {
	if job.wakeup.TaskID == "" || usesTaskLocalContext(job.wakeup.Reason) {
		return nil, nil
	}
	return view(ctx, s, func(r domain.Reader) (*domain.NativeExecutionScope, error) {
		return currentNativeExecutionScope(r, job)
	})
}

func currentNativeExecutionScope(r domain.Reader, job run) (*domain.NativeExecutionScope, error) {
	if job.wakeup.TaskID == "" || usesTaskLocalContext(job.wakeup.Reason) {
		return nil, nil
	}
	turn, err := r.Turn(job.turn.ID)
	if err != nil {
		return nil, err
	}
	if turn.State != domain.RunStarting || turn.CancelRequestedAt != nil ||
		turn.ClaimToken != job.turn.ClaimToken || turn.Scope != job.turn.Scope ||
		turn.MemberID != job.member.ID || turn.TaskID != job.wakeup.TaskID || turn.WakeupID != job.wakeup.ID {
		return nil, domain.PreconditionFailed
	}
	w, err := r.Wakeup(turn.WakeupID)
	if err != nil {
		return nil, err
	}
	if w.State != domain.WakeupClaimed || w.Scope != turn.Scope || w.MemberID != turn.MemberID ||
		w.DeliveryID != turn.DeliveryID || w.TaskID != job.wakeup.TaskID ||
		w.AssignmentID != job.wakeup.AssignmentID || w.Reason != job.wakeup.Reason {
		return nil, domain.PreconditionFailed
	}
	task, err := r.Task(turn.Scope, w.TaskID)
	if err != nil {
		return nil, err
	}
	if task.Kind != domain.CodingTask && (task.WorkspaceWrite || task.Mandate == nil || len(task.Mandate.GrantIDs) == 0) {
		return nil, nil
	}
	member, err := r.Member(turn.Scope, turn.MemberID)
	if err != nil {
		return nil, err
	}
	if member.Status != domain.MemberActive || member.ProviderID != job.member.ProviderID ||
		(member.TaskID != "" && member.TaskID != task.ID) {
		return nil, domain.Forbidden
	}
	attempt, err := r.TurnAttempt(turn.ID)
	if err != nil {
		return nil, err
	}
	if attempt.ID != job.attempt.ID || attempt.ID != w.AttemptID || attempt.ID != task.ActiveAttemptID ||
		attempt.State != domain.RunStarting || attempt.CancelRequestedAt != nil ||
		attempt.TaskID != task.ID || attempt.TaskRevision != task.Revision || attempt.TaskRevision != job.attempt.TaskRevision ||
		attempt.AssignmentID != w.AssignmentID {
		return nil, domain.PreconditionFailed
	}
	if task.Status != domain.TaskOpen || task.Assignment == nil || task.Mandate == nil ||
		task.Assignment.ID != w.AssignmentID || task.Assignment.MandateID != task.Mandate.ID ||
		task.Assignment.MemberID != member.ID || task.Mandate.AssigneeMemberID != member.ID {
		return nil, domain.Forbidden
	}
	if _, err := taskAuthority(r, turn.Scope, task); err != nil {
		return nil, err
	}
	grants, err := taskGrants(r, turn.Scope, task, member.ID)
	if err != nil {
		return nil, err
	}
	if len(grants) == 0 {
		if task.WorkspaceWrite {
			return nil, domain.Forbidden
		}
		return nil, nil
	}
	project, err := r.Project(turn.ProjectID)
	if err != nil {
		return nil, err
	}
	if project.NodeID == "" {
		return nil, domain.PreconditionFailed
	}
	if w.UseWorktree != (attempt.Worktree != nil) || (job.attempt.Worktree != nil) != (attempt.Worktree != nil) ||
		(attempt.Worktree != nil && (*attempt.Worktree != *job.attempt.Worktree ||
			attempt.Worktree.State != domain.WorktreeActive || attempt.Worktree.BaseCommit != w.BaseCommit)) {
		return nil, domain.PreconditionFailed
	}
	claims, err := r.Claims(turn.ID)
	if err != nil {
		return nil, err
	}
	writable := make(map[string]bool, len(claims))
	for _, claim := range claims {
		if claim.NodeID != project.NodeID || claim.TurnID != turn.ID || claim.Scope != turn.Scope || claim.AttemptID != attempt.ID || claim.MemberID != member.ID {
			return nil, domain.PreconditionFailed
		}
		writable[claim.Key] = true
	}
	return nativeExecutionRoots(r, project, attempt.Worktree, grants, writable, task.WorkspaceWrite)
}

func nativeExecutionRoots(r domain.Reader, project domain.Project, worktree *domain.Worktree, grants []domain.WorkspaceGrant, claimed map[string]bool, wantWrite bool) (*domain.NativeExecutionScope, error) {
	scope := domain.NativeExecutionScope{NodeID: project.NodeID}
	var preferred string
	usedClaims := make(map[string]bool, len(claimed))
	roots := make(map[string]domain.NativeExecutionRoot, len(grants))
	for _, grant := range grants {
		if grant.NodeID != project.NodeID || (grant.GrantInput.Scope != domain.ReadWrite && grant.GrantInput.Scope != domain.ReadOnly) {
			return nil, domain.Forbidden
		}
		directory, err := checkedGrantRoot(r, grant)
		if err != nil {
			return nil, err
		}
		root := domain.NativeExecutionRoot{GrantID: grant.ID, ResourceKey: grant.ResourceKey, Path: directory.LocalPath,
			Writable: wantWrite && grant.GrantInput.Scope == domain.ReadWrite}
		if worktree == nil && grant.ResolvedRoot == project.RootPath {
			preferred = root.Path
		}
		if worktree != nil && grant.ResolvedRoot == project.RootPath {
			path, key, _, err := workspacefs.ResolveRoot(worktree.Path)
			if err != nil || path != worktree.Path || key == root.ResourceKey {
				return nil, domain.PreconditionFailed
			}
			root.Path, root.ResourceKey = path, key
			if root.Writable {
				preferred = path
				scope.GitControlFile = filepath.Join(path, ".git")
				scope.WorktreeGit = &domain.NativeWorktreeGit{SourceRoot: project.RootPath, BaseCommit: worktree.BaseCommit}
			}
		} else if worktree != nil && root.Writable &&
			(containsPath(grant.ResolvedRoot, project.RootPath) || containsPath(project.RootPath, grant.ResolvedRoot)) {
			return nil, domain.Problem{Code: domain.PreconditionFailed, Message: "同时授权的写入目录与源仓库重叠，无法启动独立工作树执行"}
		}
		if root.Writable {
			if !claimed[root.ResourceKey] {
				return nil, domain.Forbidden
			}
			usedClaims[root.ResourceKey] = true
		}
		prior, duplicate := roots[root.ResourceKey]
		if duplicate && prior.Path != root.Path {
			return nil, domain.PreconditionFailed
		}
		if !duplicate || compareNativeRoots(root, prior) < 0 {
			roots[root.ResourceKey] = root
		}
	}
	if len(roots) == 0 || (wantWrite && len(usedClaims) == 0) || len(usedClaims) != len(claimed) ||
		(worktree != nil && preferred == "") {
		return nil, domain.Forbidden
	}
	for _, root := range roots {
		scope.Roots = append(scope.Roots, root)
	}
	slices.SortFunc(scope.Roots, compareNativeRoots)
	scope.WorkingDir = scope.Roots[0].Path
	for _, root := range scope.Roots {
		if root.Path == preferred && root.Writable == scope.Roots[0].Writable {
			scope.WorkingDir = root.Path
			break
		}
	}
	return &scope, nil
}

func compareNativeRoots(a, b domain.NativeExecutionRoot) int {
	if a.Writable != b.Writable {
		if a.Writable {
			return -1
		}
		return 1
	}
	if byPath := cmp.Compare(a.Path, b.Path); byPath != 0 {
		return byPath
	}
	return cmp.Compare(a.GrantID, b.GrantID)
}
