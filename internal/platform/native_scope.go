package platform

import (
	"context"
	"path/filepath"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

type nativeScopeTransport interface {
	domain.NativeWorkerInspector
	SupportsNativeExecution(string) bool
}

func supportsNativeScope(transport domain.Provider, providerID string) bool {
	node, ok := transport.(nativeScopeTransport)
	return ok && node.SupportsNativeExecution(providerID)
}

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
	member, err := r.Member(turn.Scope, turn.MemberID)
	if err != nil {
		return nil, err
	}
	if member.Status != domain.MemberActive || member.ProviderID != job.configuredMember().ProviderID ||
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
	sources, err := taskProjectRoots(r, turn.Scope, task, member.ID)
	if err != nil {
		return nil, err
	}
	if len(sources) == 0 {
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
	return nativeExecutionRoots(r, project, attempt.Worktree, sources, writable)
}

func nativeExecutionRoots(r domain.Reader, project domain.Project, worktree *domain.Worktree, sources []domain.ProjectRoot, claimed map[string]bool) (*domain.NativeExecutionScope, error) {
	if len(sources) != 1 || sources[0].ID != project.ID || sources[0].NodeID != project.NodeID || sources[0].ResolvedRoot != project.RootPath || sources[0].ResourceKey != project.RootResourceKey {
		return nil, domain.PreconditionFailed
	}
	source := sources[0]
	directory, err := checkedProjectRoot(r, source)
	if err != nil {
		return nil, err
	}
	root := domain.NativeExecutionRoot{ProjectID: source.ID, ResourceKey: source.ResourceKey, Path: directory.LocalPath, Writable: true}
	scope := domain.NativeExecutionScope{NodeID: project.NodeID}
	if worktree != nil {
		path, key, _, err := workspacefs.ResolveRoot(worktree.Path)
		if err != nil || path != worktree.Path || key == root.ResourceKey {
			return nil, domain.PreconditionFailed
		}
		root.Path, root.ResourceKey = path, key
		scope.GitControlFile = filepath.Join(path, ".git")
		scope.WorktreeGit = &domain.NativeWorktreeGit{SourceRoot: project.RootPath, BaseCommit: worktree.BaseCommit}
	}
	if len(claimed) != 1 || !claimed[root.ResourceKey] {
		return nil, domain.Forbidden
	}
	scope.WorkingDir = root.Path
	scope.Roots = []domain.NativeExecutionRoot{root}
	return &scope, nil
}
