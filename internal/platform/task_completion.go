package platform

import (
	"errors"
	"strings"

	"agentworkspace/internal/domain"
)

func requireCompletedTaskAttempt(r domain.Reader, task domain.TaskDetails, a domain.Attempt, turn domain.Turn) error {
	if task.PauseState != "" || task.ProjectID != turn.ProjectID || task.ChannelID != turn.ChannelID || a.ProjectID != turn.ProjectID || a.ChannelID != turn.ChannelID ||
		task.ID != a.TaskID || task.Revision != a.TaskRevision ||
		a.TurnID != turn.ID || turn.TaskID != task.ID || task.AssigneeMemberID != turn.MemberID ||
		a.State != domain.RunSucceeded || turn.State != domain.RunSucceeded || turn.Receipt == nil ||
		turn.Receipt.State != domain.RunSucceeded || turn.Receipt.FinishedAt == nil || turn.AcceptedAt == nil ||
		turn.CancelRequestedAt != nil || a.CancelRequestedAt != nil ||
		task.Mandate == nil || task.Mandate.AssigneeMemberID != turn.MemberID {
		return domain.PreconditionFailed
	}
	switch task.Status {
	case domain.TaskOpen:
		if task.ActiveAttemptID != a.ID || task.Assignment == nil || task.Assignment.Status != domain.AssignmentActive ||
			task.Assignment.ID != a.AssignmentID || task.Assignment.TaskID != task.ID ||
			task.Assignment.MemberID != turn.MemberID || task.Assignment.MandateID != task.Mandate.ID {
			return domain.PreconditionFailed
		}
	case domain.TaskCompleted:
		if task.CompletedAttemptID != a.ID || task.CompletedAt == nil || task.Assignment != nil {
			return domain.PreconditionFailed
		}
	default:
		return domain.PreconditionFailed
	}
	member, err := r.Member(turn.Scope, turn.MemberID)
	if err != nil {
		return err
	}
	retired := task.Status == domain.TaskCompleted && member.Status == domain.MemberLeft &&
		member.TaskID == task.ID && member.JoinKind == domain.CreatedJoin && member.Lifecycle == domain.Temporary
	if member.Status != domain.MemberActive && !retired {
		return domain.PreconditionFailed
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
	if task.Status == domain.TaskOpen {
		result, err := r.OwnerOutcome(a)
		if err != nil {
			return err
		}
		if result == domain.TaskPartial {
			return incompleteDelivery
		}
		if result != "" && result != domain.TaskCompleted {
			return domain.PreconditionFailed
		}
	}
	return nil
}

var incompleteDelivery = domain.Problem{Code: domain.PreconditionFailed, Message: "完整需求尚未交付"}

func completeTaskIfReady(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, taskID domain.ID) error {
	if taskID == "" {
		return nil
	}
	task, err := tx.Task(scope, taskID)
	if err != nil || task.Status != domain.TaskOpen || task.ActiveAttemptID == "" {
		return err
	}
	owner, err := tx.Attempt(task.ProjectID, task.ActiveAttemptID)
	if err != nil || owner.State != domain.RunSucceeded || owner.TurnID == "" {
		return err
	}
	turn, err := tx.Turn(owner.TurnID)
	if err != nil {
		return err
	}
	readiness := requireCompletedTaskAttempt(tx, task, owner, turn)
	if err := readiness; err != nil && err != incompleteDelivery {
		if errors.Is(err, domain.PreconditionFailed) || errors.Is(err, domain.Forbidden) || errors.Is(err, domain.NotFound) {
			return nil
		}
		return err
	}
	if owner.Worktree != nil {
		seal, err := tx.WorktreeSeal(task.ProjectID, owner.ID)
		if err != nil || seal.Revision == "" {
			return err
		}
	}
	if readiness == incompleteDelivery {
		return resumeIncompleteDelivery(tx, events, task, turn)
	}
	at := now()
	assignment := *task.Assignment
	assignment.Status, assignment.EndedAt = domain.AssignmentCompleted, &at
	if err := tx.SaveAssignment(assignment); err != nil {
		return err
	}
	task.Status, task.CompletedAttemptID, task.CompletedAt = domain.TaskCompleted, owner.ID, &at
	task.ActiveAttemptID = ""
	if err := tx.SaveTask(task.Task); err != nil {
		return err
	}
	summary := "负责人已完成本轮执行，未提供结果摘要。"
	if turn.ReplyMessageID != "" {
		reply, err := tx.Message(scope, turn.ReplyMessageID)
		if err != nil {
			return err
		}
		if reply.SenderID == task.AssigneeMemberID && reply.SourceKind == domain.SourceMember && strings.TrimSpace(reply.Content) != "" {
			summary = ownerAnnouncement(task.Title, reply.Content)
		}
	}
	if _, err := recordAnnouncement(tx, events, scope, task.ID, task.AssigneeMemberID, domain.SourceMember, summary); err != nil {
		return err
	}
	if err := releaseTaskTeam(tx, events, scope, task.ID); err != nil {
		return err
	}
	emit(events, domain.EventTask, scope, task.ID)
	return nil
}

func ownerAnnouncement(title, reply string) string {
	prefix := "负责人已完成本轮执行（" + textExcerpt(strings.Join(strings.Fields(title), " "), 42) + "）。"
	result := strings.Join(strings.Fields(reply), " ")
	if len(prefix)+len(result) <= 240 {
		return prefix + result
	}
	const more = "…（完整报告见子区）"
	tail := []rune(result)
	budget := 240 - len(prefix) - len(more)
	start := len(tail)
	for start > 0 && budget >= len(string(tail[start-1])) {
		start--
		budget -= len(string(tail[start]))
	}
	return prefix + "…" + string(tail[start:]) + strings.TrimPrefix(more, "…")
}
