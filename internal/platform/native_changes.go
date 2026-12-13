package platform

import (
	"context"
	"log/slog"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

func nativeChangesAuthorized(r domain.Reader, job run, scope domain.NativeExecutionScope) bool {
	task, err := r.Task(job.turn.Scope, job.attempt.TaskID)
	if err != nil || task.ActiveAttemptID != job.attempt.ID || task.Revision != job.attempt.TaskRevision || !task.WorkspaceWrite || task.Assignment == nil ||
		task.Assignment.ID != job.attempt.AssignmentID || task.Assignment.MemberID != job.member.ID {
		return false
	}
	if _, err := taskAuthority(r, job.turn.Scope, task); err != nil {
		return false
	}
	grants, err := taskGrants(r, job.turn.Scope, task, job.member.ID)
	if err != nil || runtimeMemberCurrent(r, job) != nil {
		return false
	}
	project, err := r.Project(job.turn.ProjectID)
	if err != nil || project.NodeID != scope.NodeID {
		return false
	}
	claims, err := r.Claims(job.turn.ID)
	if err != nil {
		return false
	}
	writable := make(map[string]bool, len(claims))
	for _, claim := range claims {
		if claim.NodeID != project.NodeID || claim.TurnID != job.turn.ID || claim.Scope != job.turn.Scope || claim.AttemptID != job.attempt.ID || claim.MemberID != job.member.ID {
			return false
		}
		writable[claim.Key] = true
	}
	current, err := nativeExecutionRoots(r, project, nil, grants, writable, true)
	return err == nil && current.Fingerprint() == scope.Fingerprint()
}

func (s *Service) captureNativeChanges(ctx context.Context, job run, receipt domain.ExecutionReceipt, plan preparedRun) (domain.RunChanges, []domain.ID) {
	var empty domain.RunChanges
	scope := *plan.request.NativeScope
	if deadline, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline.Add(-2*time.Second))
		defer cancel()
	}
	err := s.read(ctx, func(r domain.Reader) error {
		turn, err := r.Turn(job.turn.ID)
		if err != nil || turn.ClaimToken != job.turn.ClaimToken || turn.Scope != job.turn.Scope || turn.MemberID != job.member.ID ||
			turn.Process.BootID != receipt.NativeWorker.Lease.Worker.BootID || (receipt.Process.PID != 0 && receipt.Process != turn.Process) ||
			(turn.State != domain.RunRunning && turn.State != domain.RunCancelRequested) {
			return domain.PreconditionFailed
		}
		record, err := r.NativeWorkerRecord(turn.Scope, turn.ID)
		if err != nil || record.Lease != receipt.NativeWorker.Lease || record.Lease.ScopeHash != scope.Fingerprint() ||
			record.Scope.Fingerprint() != record.Lease.ScopeHash || record.Baseline != plan.nativeBaseline || !nativeChangesAuthorized(r, job, scope) {
			return domain.PreconditionFailed
		}
		return nil
	})
	roots := nativeInventoryRoots(scope)
	if err != nil || s.validateNativeInventoryRoots(roots) != nil {
		return empty, nil
	}
	binding := nativeInventoryBinding(job.turn, scope)
	before, err := workspacefs.LoadNativeInventory(ctx, s.nativeInventoryDir(), workspacefs.NativeInventoryRef(plan.nativeBaseline), binding)
	if err != nil {
		slog.Warn("无法核对原生执行前的目录证据", "attempt_id", job.attempt.ID)
		return empty, nil
	}
	var samples workspacefs.NativeSamples
	after, err := workspacefs.CaptureNativeInventoryWithSamples(ctx, binding, roots, &samples)
	if err != nil {
		slog.Warn("无法采集原生执行后的目录证据", "attempt_id", job.attempt.ID)
		return empty, nil
	}
	files, partial, err := workspacefs.NativeFileChanges(ctx, before, after, job.nativeBefore, &samples)
	if err != nil || len(files) == 0 {
		return empty, nil
	}
	var grants []domain.ID
	for _, root := range scope.Roots {
		if root.Writable {
			grants = append(grants, root.GrantID)
		}
	}
	return domain.RunChanges{Scope: job.turn.Scope, RunID: job.turn.ID, AttemptID: job.attempt.ID, MemberID: job.turn.MemberID,
		Source: "native", Files: files, Partial: partial}, grants
}
