package platform

import "agentworkspace/internal/domain"

func reopenTask(tx domain.Transaction, scope domain.Scope, task domain.TaskDetails, owner domain.ID) error {
	if task.Mandate == nil || task.Assignment != nil || task.Status != domain.TaskCompleted {
		return domain.Conflict
	}
	if owner == "" {
		owner = task.AssigneeMemberID
	}
	member, err := tx.Member(scope, owner)
	if err != nil {
		return err
	}
	p, err := policy(tx, scope)
	if err != nil {
		return err
	}
	eligible, err := eligibleWorker(tx, scope, p, task.ID)
	if err != nil {
		return err
	}
	if member.Status != domain.MemberActive {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "负责人已离开，原任务和变更已保留。可重新邀请或明确指定其他负责人。"}
	}
	if !eligible(member) {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "负责人当前不可用，请检查其运行器和频道设置。原任务和变更已保留。"}
	}
	previous, err := tx.Attempt(scope.ProjectID, task.CompletedAttemptID)
	if err != nil {
		return err
	}
	turn, err := tx.Turn(previous.TurnID)
	if err != nil {
		return err
	}
	if turn.Scope != scope || turn.TaskID != task.ID || turn.MemberID != task.AssigneeMemberID || turn.State != domain.RunSucceeded {
		return domain.PreconditionFailed
	}
	if err := tx.ReopenTask(task.Task, previous, owner); err != nil {
		return err
	}
	assignment := previous.AssignmentID
	if owner != task.AssigneeMemberID {
		if err := tx.EndMandate(scope, task.Mandate.ID, domain.MandateSuperseded, "用户指定新的续做负责人", now()); err != nil {
			return err
		}
		task.AssigneeMemberID = owner
		auth := admissionAuthority{source: task.Mandate.OriginMessageID, kind: domain.ExplicitAuthority, generation: task.Mandate.AuthorityGeneration + 1, parent: task.Mandate.ParentMandateID}
		_, next, err := assignAuthorized(tx, scope, task.Task, owner, p, auth)
		if err != nil {
			return err
		}
		assignment = next.ID
	}
	if err := linkTaskMessage(tx, scope, task.ID, turn.ReplyMessageID, domain.Platform, "prior_result"); err != nil {
		return err
	}
	return tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: scope, ActorID: domain.LocalUser, Type: "task_reopened", EntityType: "task", EntityID: task.ID, Payload: auditPayload(map[string]any{
		"previous_attempt_id": previous.ID, "completed_at": task.CompletedAt, "previous_owner": turn.MemberID, "owner": owner, "assignment_id": assignment,
	}), CreatedAt: now()})
}
