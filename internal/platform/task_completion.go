package platform

import (
	"errors"

	"agentworkspace/internal/domain"
)

func requireCompletedTaskAttempt(r domain.Reader, task domain.TaskDetails, a domain.Attempt, turn domain.Turn) error {
	if task.ProjectID != turn.ProjectID || task.ChannelID != turn.ChannelID || a.ProjectID != turn.ProjectID || a.ChannelID != turn.ChannelID ||
		task.ID != a.TaskID || task.Revision != a.TaskRevision ||
		a.TurnID != turn.ID || turn.TaskID != task.ID || task.AssigneeMemberID != turn.MemberID ||
		a.State != domain.RunSucceeded || turn.State != domain.RunSucceeded || turn.Receipt == nil ||
		turn.Receipt.State != domain.RunSucceeded || turn.Receipt.FinishedAt == nil || turn.AcceptedAt == nil ||
		turn.CancelRequestedAt != nil || a.CancelRequestedAt != nil ||
		task.Mandate == nil || task.Mandate.AssigneeMemberID != turn.MemberID {
		return domain.PreconditionFailed
	}
	switch task.Status {
	case domain.TaskOpen, domain.TaskSubmitted:
		if task.ActiveAttemptID != a.ID || task.Assignment == nil || task.Assignment.Status != domain.AssignmentActive ||
			task.Assignment.ID != a.AssignmentID || task.Assignment.TaskID != task.ID ||
			task.Assignment.MemberID != turn.MemberID || task.Assignment.MandateID != task.Mandate.ID {
			return domain.PreconditionFailed
		}
		member, err := r.Member(turn.Scope, turn.MemberID)
		if err != nil {
			return err
		}
		if member.Status != domain.MemberActive {
			return domain.PreconditionFailed
		}
	case domain.TaskAccepted:
		if task.CurrentSubmissionID == "" {
			return domain.PreconditionFailed
		}
	default:
		return domain.PreconditionFailed
	}
	if task.CurrentSubmissionID != "" {
		sub, err := r.Submission(turn.Scope, task.CurrentSubmissionID)
		if err != nil {
			return err
		}
		if sub.AttemptID != a.ID {
			return domain.PreconditionFailed
		}
	}
	if err := requireActiveScope(r, turn.Scope); err != nil {
		if errors.Is(err, archivedScope) {
			return domain.Problem{Code: domain.PreconditionFailed, Message: archivedScope.Message}
		}
		return err
	}
	if _, err := taskAuthority(r, turn.Scope, task); err != nil {
		return err
	}
	wake, err := r.Wakeup(turn.WakeupID)
	if err != nil {
		return err
	}
	if wake.Scope != turn.Scope || wake.State != domain.WakeupSettled || wake.TaskID != task.ID || wake.AssignmentID != a.AssignmentID ||
		wake.MemberID != turn.MemberID || wake.AttemptID != a.ID || wake.DeliveryID != turn.DeliveryID ||
		(a.ActorID != turn.MemberID && (a.ActorID != domain.LocalUser || wake.Reason != "start_attempt")) {
		return domain.PreconditionFailed
	}
	if turn.Receipt.NativeWorker != nil {
		worker, err := matchedNativeWorker(r, turn, turn.Receipt)
		if errors.Is(err, domain.PreconditionFailed) {
			return domain.PreconditionFailed
		}
		if err != nil {
			return err
		}
		if a.Worktree != nil && !workerOwnsVerificationSource(worker, a.Worktree.Path) {
			return domain.PreconditionFailed
		}
	} else if _, err := r.NativeWorkerRecord(turn.Scope, turn.ID); err == nil {
		return domain.PreconditionFailed
	} else if !errors.Is(err, domain.NotFound) {
		return err
	}
	pending, err := r.TaskWorkPending(a)
	if err != nil {
		return err
	}
	if pending {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "本次任务仍有待处理的工作或待核对的写入"}
	}
	return nil
}
