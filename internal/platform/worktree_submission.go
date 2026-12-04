package platform

import (
	"errors"
	"strings"

	"agentworkspace/internal/domain"
)

func queueWorktreeVolumeSubmission(tx domain.Transaction, a access, in domain.ToolSubmitInput) (domain.Submission, error) {
	var out domain.Submission
	if in.TaskID != a.task.ID || a.attempt.ID == "" || a.attempt.Worktree == nil ||
		a.task.ActiveAttemptID != a.attempt.ID || a.task.Status != domain.TaskOpen || strings.TrimSpace(in.Summary) == "" {
		return out, domain.PreconditionFailed
	}
	volume, err := readWorktreeVolume(tx, a.turn, a.attempt.ID)
	if err != nil {
		return out, err
	}
	if volume == nil || volume.Lease == nil || volume.Fence != "" || volume.Lease.Control != a.turn.Process {
		return out, domain.PreconditionFailed
	}
	if _, err := tx.WorktreeVolumeSubmission(a.turn.Scope, a.attempt.ID); !errors.Is(err, domain.NotFound) {
		if err != nil {
			return out, err
		}
		return out, domain.Problem{Code: domain.Conflict, Message: "本次提交已经登记，等待工作树卷封存"}
	}
	out = domain.Submission{Pending: true, TaskID: a.task.ID, TaskRevision: a.task.Revision, SubmittedBy: a.member.ID, CreatedAt: now(),
		SubmissionInput: domain.SubmissionInput{AttemptID: a.attempt.ID, Summary: in.Summary, Artifacts: in.Artifacts}}
	if err := requireCurrentDependencies(tx, a.task); err != nil {
		return domain.Submission{}, err
	}
	if _, err := submissionArtifactGrantIDs(tx, a.turn.Scope, out); err != nil {
		return domain.Submission{}, err
	}
	pending := domain.WorktreeVolumeSubmission{Submission: out, AssignmentID: a.attempt.AssignmentID,
		AuthorityGeneration: a.task.Mandate.AuthorityGeneration, TurnID: a.turn.ID, VolumeGeneration: volume.Generation}
	err = tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: a.turn.Scope, ActorID: a.member.ID, Type: "worktree_volume_submission",
		EntityType: "worktree", EntityID: a.attempt.ID, Payload: auditPayload(pending), CreatedAt: out.CreatedAt})
	return out, err
}

func finishWorktreeVolumeSubmission(tx domain.Transaction, events *[]domain.Event, job run, turn domain.Turn,
	volume domain.WorktreeVolumeRecord, seal domain.WorktreeSeal) error {
	staged, err := tx.WorktreeVolumeSubmission(turn.Scope, job.attempt.ID)
	if errors.Is(err, domain.NotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	pending := staged.Submission
	if job.attempt.Worktree == nil || !pending.Pending || staged.TurnID != turn.ID || pending.SubmittedBy != turn.MemberID ||
		staged.VolumeGeneration != volume.Generation || pending.TaskID != job.attempt.TaskID ||
		pending.AttemptID != job.attempt.ID || seal.BaseCommit != job.attempt.Worktree.BaseCommit {
		return domain.PreconditionFailed
	}
	a, err := memberAccess(tx, executionIdentity(turn, job.wakeup), domain.ToolSubmitResult, true)
	if err == nil && (a.task.Status != domain.TaskOpen || a.task.Revision != pending.TaskRevision ||
		a.attempt.ID != pending.AttemptID || a.attempt.AssignmentID != staged.AssignmentID ||
		a.task.Mandate.AuthorityGeneration != staged.AuthorityGeneration || a.task.ActiveAttemptID != a.attempt.ID) {
		err = domain.PreconditionFailed
	}
	if err == nil {
		err = requireCurrentDependencies(tx, a.task)
	}
	if err == nil {
		_, err = submissionArtifactGrantIDs(tx, turn.Scope, pending)
	}
	if errors.Is(err, domain.Forbidden) || errors.Is(err, domain.Unauthorized) || errors.Is(err, domain.NotFound) ||
		errors.Is(err, domain.Conflict) || errors.Is(err, domain.PreconditionFailed) || errors.Is(err, domain.PreconditionRequired) {
		_, err := recordMessage(tx, events, turn.Scope, domain.Platform, domain.SourcePlatform, "工作树已封存，但当前任务或授权已变化，未将本次结果提交验收。")
		return err
	}
	if err != nil {
		return err
	}
	_, err = submit(tx, events, turn.Scope, pending.TaskID, pending.SubmissionInput, pending.SubmittedBy, seal)
	return err
}
