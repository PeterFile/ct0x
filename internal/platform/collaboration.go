package platform

import (
	"strings"

	"agentworkspace/internal/domain"
)

func delegateWork(tx domain.Transaction, events *[]domain.Event, a access, in domain.ToolDelegateInput) (domain.WorkDelegation, error) {
	var out domain.WorkDelegation
	if a.attempt.ID == "" || a.task.Status != domain.TaskOpen || in.TaskID != a.task.ID || in.DelegateMemberID == a.member.ID {
		return out, domain.Forbidden
	}
	if strings.TrimSpace(in.Question) == "" || len(in.Question) > 4096 {
		return out, domain.Invalid
	}
	p, err := policy(tx, a.turn.Scope)
	if err != nil {
		return out, err
	}
	if !p.Enabled || !p.AllowPreparation || p.DiscussionBudget == 0 {
		return out, domain.Forbidden
	}
	target, err := tx.Member(a.turn.Scope, in.DelegateMemberID)
	if err != nil {
		return out, err
	}
	if target.Status != domain.MemberActive || (target.TaskID != "" && target.TaskID != a.task.ID) {
		return out, domain.Forbidden
	}
	for _, ref := range in.Artifacts {
		v, err := tx.ArtifactVersion(a.turn.Scope, ref)
		if err != nil {
			return out, err
		}
		if !taskArtifact(a.task, v, ref) {
			return out, domain.Forbidden
		}
	}
	notice, err := recordMessage(tx, events, a.turn.Scope, a.member.ID, domain.SourceMember, in.Question)
	if err != nil {
		return out, err
	}
	out = domain.WorkDelegation{ID: newID(), Scope: a.turn.Scope, TaskID: a.task.ID, TaskRevision: a.task.Revision,
		AssignmentID: a.task.Assignment.ID, MandateID: a.task.Mandate.ID, AuthorityGeneration: a.task.Mandate.AuthorityGeneration,
		OwnerMemberID: a.member.ID, AuthorTurnID: a.turn.ID, AuthorAttemptID: a.attempt.ID, DelegateMemberID: target.ID, Question: in.Question,
		Artifacts: in.Artifacts, NoticeMessageID: notice.ID, Status: "open", CreatedAt: now(), MaxDelegations: min(4, p.DiscussionBudget)}
	d, err := enqueue(tx, events, notice, target.ID, domain.Wakeup{TaskID: a.task.ID, AssignmentID: a.task.Assignment.ID, Reason: "delegation:" + string(out.ID)})
	if err != nil {
		return out, err
	}
	out.DeliveryID = d.ID
	if err := tx.InsertDelegation(out); err != nil {
		return out, err
	}
	emit(events, domain.EventTask, out.Scope, out.TaskID)
	return out, nil
}

func handbackWork(tx domain.Transaction, events *[]domain.Event, a access, in domain.ToolHandbackInput) (domain.WorkReport, error) {
	var out domain.WorkReport
	if a.task.ID == "" || in.TaskID != a.task.ID || (a.delegation != nil && a.delegation.ID != in.DelegationID) ||
		(a.delegation == nil && (in.DelegationID != "" || a.attempt.ID == "")) {
		return out, domain.Forbidden
	}
	if strings.TrimSpace(in.Report) == "" || len(in.Report) > 8192 {
		return out, domain.Invalid
	}
	for _, ref := range in.Artifacts {
		v, err := tx.ArtifactVersion(a.turn.Scope, ref)
		if err != nil {
			return out, err
		}
		if !taskArtifact(a.task, v, ref) {
			return out, domain.Forbidden
		}
	}
	notice, err := recordMessage(tx, events, a.turn.Scope, a.member.ID, domain.SourceMember, in.Report)
	if err != nil {
		return out, err
	}
	out = domain.WorkReport{ID: newID(), Scope: a.turn.Scope, TaskID: a.task.ID, TaskRevision: a.task.Revision, DelegationID: in.DelegationID,
		AssignmentID: a.task.Assignment.ID, MandateID: a.task.Mandate.ID, MemberID: a.member.ID, AuthorTurnID: a.turn.ID,
		AuthorAttemptID: a.attempt.ID, Report: in.Report, Artifacts: in.Artifacts, NoticeMessageID: notice.ID, CreatedAt: now(),
		AuthorityGeneration: a.task.Mandate.AuthorityGeneration}
	if a.delegation != nil {
		owner, err := tx.Member(a.turn.Scope, a.delegation.OwnerMemberID)
		if err != nil {
			return out, err
		}
		if owner.Status != domain.MemberActive {
			return out, domain.Conflict
		}
		d, err := enqueue(tx, events, notice, owner.ID, domain.Wakeup{TaskID: a.task.ID, AssignmentID: a.task.Assignment.ID, Reason: "delegation_report"})
		if err != nil {
			return out, err
		}
		out.DeliveryID = d.ID
	} else {
		p, err := policy(tx, a.turn.Scope)
		if err != nil {
			return out, err
		}
		if p.CoordinatorMemberID == "" || p.CoordinatorMemberID == a.member.ID {
			return out, domain.Forbidden
		}
		coordinator, err := tx.Member(a.turn.Scope, p.CoordinatorMemberID)
		if err != nil {
			return out, err
		}
		if coordinator.Status != domain.MemberActive {
			return out, domain.Conflict
		}
		out.CoordinatorMemberID = coordinator.ID
		if _, err := enqueue(tx, events, notice, coordinator.ID, domain.Wakeup{Reason: "work_handback"}); err != nil {
			return out, err
		}
	}
	if err := tx.InsertWorkReport(out); err != nil {
		return out, err
	}
	emit(events, domain.EventTask, out.Scope, out.TaskID)
	return out, nil
}

func taskArtifact(task domain.TaskDetails, v domain.ArtifactVersion, ref domain.ArtifactRef) bool {
	if task.ID == "" {
		return false
	}
	if v.SourceTaskID == task.ID {
		return true
	}
	for _, dep := range task.Pins {
		if dep.Pin != nil && dep.Pin.ArtifactRef == ref {
			return true
		}
	}
	return false
}
