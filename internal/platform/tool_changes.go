package platform

import (
	"context"
	"log/slog"
	"slices"
	"strconv"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

func (s *Service) withToolChanges(ctx context.Context, job run, prior domain.RunChanges) (domain.RunChanges, []domain.TurnExecutionRoot) {
	var ops []domain.WorkspaceOperation
	var roots []domain.TurnExecutionRoot
	err := s.read(ctx, func(r domain.Reader) error {
		var err error
		ops, err = r.Operations(job.turn.ID)
		if err != nil || len(ops) == 0 {
			return err
		}
		roots, err = r.TurnExecutionRoots(job.turn.ID)
		return err
	})
	if err != nil || len(roots) == 0 {
		return prior, nil
	}
	touched := make(map[string]bool)
	for _, op := range ops {
		if op.Outcome != domain.OperationDone {
			continue
		}
		if op.TurnID != job.turn.ID || op.AttemptID != job.attempt.ID || op.MemberID != job.member.ID || op.ProjectID != job.turn.ProjectID ||
			op.ChannelID != job.turn.ChannelID || op.TaskID != job.turn.TaskID || op.TaskRevision != job.attempt.TaskRevision || op.AssignmentID != job.attempt.AssignmentID {
			return prior, nil
		}
		touched[op.ResourceKey] = true
	}
	var used []domain.TurnExecutionRoot
	layout := make(map[string]workspacefs.OperationRoot)
	for i, root := range roots {
		if !touched[root.ResourceKey] || job.attempt.Worktree != nil && root.SourceGrantID == job.worktreeSourceGrant().ID {
			continue
		}
		entry := workspacefs.OperationRoot{Existing: job.preexisting[root.ResourceKey]}
		if len(roots) > 1 {
			entry.Prefix = "目录 " + strconv.Itoa(i+1) + "/"
		}
		layout[root.ResourceKey] = entry
		used = append(used, root)
	}
	if len(used) == 0 {
		return prior, nil
	}
	if deadline, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline.Add(-2*time.Second))
		defer cancel()
	}
	files, partial, err := workspacefs.OperationChanges(ctx, ops, layout, s.blobs.Open, prior.Files)
	if err != nil {
		slog.Warn("无法核对工作区文件操作差异", "attempt_id", job.attempt.ID)
		return prior, nil
	}
	if len(files) == 0 || files[0].Attribution != "confirmed" {
		prior.Files = files
		return prior, nil
	}
	if prior.Source == "" {
		prior = domain.RunChanges{Scope: job.turn.Scope, RunID: job.turn.ID, AttemptID: job.attempt.ID, MemberID: job.member.ID, Source: "workspace"}
	} else if prior.Source == "native" && !slices.ContainsFunc(files, func(f domain.FileChange) bool { return f.Attribution != "confirmed" }) {
		prior.Source = "workspace"
	}
	prior.Files, prior.Partial = files, prior.Partial || partial
	return prior, used
}

func toolChangesAuthorized(r domain.Reader, job run, roots []domain.TurnExecutionRoot) bool {
	task, err := r.Task(job.turn.Scope, job.attempt.TaskID)
	if err != nil || task.Revision != job.attempt.TaskRevision || !task.WorkspaceWrite || task.Assignment == nil || task.Assignment.ID != job.attempt.AssignmentID || runtimeMemberCurrent(r, job) != nil {
		return false
	}
	if _, err := taskAuthority(r, job.turn.Scope, task); err != nil {
		return false
	}
	claims, err := r.Claims(job.turn.ID)
	if err != nil {
		return false
	}
	for _, root := range roots {
		if root.MemberID != job.member.ID || root.Scope != job.turn.Scope || root.AttemptID != job.attempt.ID || root.NodeID != job.project.NodeID || !slices.Contains(task.Mandate.GrantIDs, root.SourceGrantID) {
			return false
		}
		if root.DelegationID == "" && (task.ActiveAttemptID != job.attempt.ID || task.Assignment.MemberID != job.member.ID) {
			return false
		}
		if !slices.ContainsFunc(claims, func(c domain.ResourceClaim) bool {
			return c.Scope == root.Scope && c.AttemptID == root.AttemptID && c.MemberID == root.MemberID && c.Key == root.ResourceKey && c.NodeID == root.NodeID
		}) {
			return false
		}
		if _, err := checkedNodeRoot(job.node.ResolveRoot, root.ResolvedRoot, root.ResourceKey); err != nil {
			return false
		}
	}
	return true
}

func saveFileChanges(tx domain.Transaction, job run, t domain.Turn, changes domain.RunChanges, grants []domain.ID, roots []domain.TurnExecutionRoot) error {
	if len(roots) > 0 && !toolChangesAuthorized(tx, job, roots) {
		return nil
	}
	if changes.Source == "worktree" {
		grants = []domain.ID{job.worktreeSourceGrant().ID}
	}
	for _, root := range roots {
		if !slices.Contains(grants, root.SourceGrantID) {
			grants = append(grants, root.SourceGrantID)
		}
	}
	changes.ReplyMessageID, changes.CreatedAt = t.ReplyMessageID, t.UpdatedAt
	if len(grants) == 0 {
		if job.projectBefore != nil && t.TaskID == "" && changes.Source == "native" {
			return tx.InsertRunChanges(changes, "")
		}
		return nil
	}
	return tx.InsertRunChanges(changes, grants[0], grants[1:]...)
}
