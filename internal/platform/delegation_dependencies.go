package platform

import (
	"errors"
	"slices"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/scheduler"
)

func validatePrerequisites(ids []domain.ID, parent domain.ID, prior []domain.WorkDelegation) error {
	for i, id := range ids {
		if id == "" || slices.Contains(ids[:i], id) {
			return domain.Problem{Code: domain.Invalid, Message: "参数 depends_on 不能包含空值或重复项，请列出不同的前序委派 ID 或 owner"}
		}
		if id == domain.OwnerPrerequisite && parent == "" {
			continue
		}
		if !slices.ContainsFunc(prior, func(d domain.WorkDelegation) bool { return d.ID == id && d.ParentDelegationID == parent }) {
			return domain.Problem{Code: domain.Invalid, Message: "参数 depends_on 只能引用本次分工已登记的同级委派 ID，首层委派还可用 owner 等待负责人产出"}
		}
	}
	return nil
}

func recordDependencyState(tx domain.Transaction, d domain.WorkDelegation) error {
	return tx.InsertAudit(domain.AuditEvent{
		ID: newID(), Scope: d.Scope, ActorID: domain.Platform, Type: d.Status, EntityType: "delegation_gate", EntityID: d.DeliveryID,
		Payload: auditPayload(d.DelegationPrerequisites), CreatedAt: now(),
	})
}

func settlePrerequisites(tx domain.Transaction, events *[]domain.Event, task domain.TaskDetails) ([]domain.WorkDelegation, error) {
	scope := domain.Scope{ProjectID: task.ProjectID, ChannelID: task.ChannelID}
	page, err := tx.Delegations(scope, task.ID, domain.PageQuery{Limit: 100})
	if err != nil {
		return nil, err
	}
	items := page.Items
	if !slices.ContainsFunc(items, func(d domain.WorkDelegation) bool {
		return d.Status == domain.DelegationWaiting && d.AssignmentID == task.Assignment.ID
	}) {
		return items, nil
	}
	reports := make(map[domain.ID]domain.WorkReport)
	for q := (domain.PageQuery{Limit: 100}); ; {
		results, err := tx.WorkReports(scope, task.ID, q)
		if err != nil {
			return nil, err
		}
		for _, r := range results.Items {
			if r.AssignmentID != task.Assignment.ID || r.TaskRevision != task.Revision || r.MandateID != task.Mandate.ID || r.AuthorityGeneration != task.Mandate.AuthorityGeneration {
				continue
			}
			if _, found := reports[r.DelegationID]; !found {
				reports[r.DelegationID] = r
			}
		}
		if results.NextCursor == "" {
			break
		}
		q.Before = results.NextCursor
	}
	var turn domain.Turn
	if task.ActiveAttemptID != "" {
		owner, err := tx.Attempt(task.ProjectID, task.ActiveAttemptID)
		if err != nil {
			return nil, err
		}
		if owner.TurnID == "" {
			turn.State = owner.State
		} else {
			turn, err = tx.Turn(owner.TurnID)
			if err != nil {
				return nil, err
			}
		}
	}
	byID := make(map[domain.ID]*domain.WorkDelegation, len(items))
	for i := range items {
		byID[items[i].ID] = &items[i]
	}
	for {
		changed := false
		for i := range items {
			d := &items[i]
			if d.Status != domain.DelegationWaiting || d.AssignmentID != task.Assignment.ID {
				continue
			}
			ids, reason, err := dependencyReports(tx, task, *d, turn, byID, reports)
			if err != nil {
				return nil, err
			}
			if reason == "" && ids == nil {
				continue
			}
			changed = true
			if reason != "" {
				if err := suppressDependency(tx, d, reason); err != nil {
					return nil, err
				}
			} else {
				d.Status, d.Notice, d.PrerequisiteReportIDs = "active", "", ids
				if err := recordDependencyState(tx, *d); err != nil {
					return nil, err
				}
			}
			emit(events, domain.EventTask, scope, task.ID)
		}
		if !changed {
			return items, nil
		}
	}
}

func suppressDependency(tx domain.Transaction, d *domain.WorkDelegation, reason string) error {
	pending, err := tx.PendingMemberDelegations(d.Scope, d.DelegateMemberID)
	if err != nil {
		return err
	}
	for _, w := range pending {
		if w.DeliveryID == d.DeliveryID {
			w.State, w.UpdatedAt = domain.WakeupSuppressed, now()
			if err := tx.SaveWakeup(w); err != nil {
				return err
			}
			d.Status, d.Notice, d.DependencyFailure = "suppressed", reason, reason
			return recordDependencyState(tx, *d)
		}
	}
	return domain.Conflict
}

func suppressOwnerDependencies(tx domain.Transaction, events *[]domain.Event, task domain.TaskDetails, author domain.ID) error {
	scope := domain.Scope{ProjectID: task.ProjectID, ChannelID: task.ChannelID}
	page, err := tx.Delegations(scope, task.ID, domain.PageQuery{Limit: 100})
	if err != nil {
		return err
	}
	for _, d := range page.Items {
		if d.Status == domain.DelegationWaiting && d.AuthorTurnID == author && slices.Contains(d.DependsOn, domain.OwnerPrerequisite) {
			if err := suppressDependency(tx, &d, "依赖的负责人无法继续执行，本次分工未启动"); err != nil {
				return err
			}
			emit(events, domain.EventTask, scope, task.ID)
		}
	}
	_, err = settlePrerequisites(tx, events, task)
	return err
}

func dependencyReports(r domain.Reader, task domain.TaskDetails, d domain.WorkDelegation, owner domain.Turn, byID map[domain.ID]*domain.WorkDelegation, reports map[domain.ID]domain.WorkReport) ([]domain.ID, string, error) {
	if d.TaskRevision != task.Revision || d.MandateID != task.Mandate.ID || d.AuthorityGeneration != task.Mandate.AuthorityGeneration {
		return nil, "依赖所属的任务授权或版本已变化，本次分工未启动", nil
	}
	var ids []domain.ID
	for _, id := range d.DependsOn {
		if id == domain.OwnerPrerequisite {
			if owner.State == domain.RunNotStarted && owner.WakeupID != "" {
				wake, err := r.Wakeup(owner.WakeupID)
				if err != nil {
					return nil, "", err
				}
				if wake.State == domain.WakeupPending && wake.RetryOfTurnID == owner.ID {
					continue
				}
			}
			if scheduler.Active(owner.State) {
				continue
			}
			report := reports[""]
			if owner.CancelRequestedAt != nil {
				switched, err := r.ExecutorSwitchOwner(task, owner.ID)
				if err != nil {
					return nil, "", err
				}
				if switched {
					continue
				}
			}
			if owner.State != domain.RunSucceeded || owner.CancelRequestedAt != nil || report.AuthorTurnID == owner.ID && report.Outcome == domain.TaskBlocked {
				return nil, "依赖的负责人执行失败、取消或受阻，本次分工未启动", nil
			}
			if report.AuthorTurnID == owner.ID && report.ReadyForDependents {
				ids = append(ids, report.ID)
			} else if owner.WakeupID == domain.ID(domain.DelegationInterimIDPrefix+string(d.AuthorTurnID)) {
				return nil, "依赖的负责人未确认产出可用，本次分工未启动", nil
			}
			continue
		}
		prior := byID[id]
		if prior == nil || prior.Status == "suppressed" || prior.AssignmentID != d.AssignmentID || prior.TaskRevision != d.TaskRevision || prior.ParentDelegationID != d.ParentDelegationID {
			return nil, "依赖的委派已失效或未能启动，本次分工未启动", nil
		}
		if prior.ExecutionState == "" || scheduler.Active(prior.ExecutionState) || prior.RetryPending() {
			continue
		}
		report, ok := reports[prior.ID]
		if prior.ExecutionState != domain.RunSucceeded || !ok {
			return nil, "依赖的委派失败、取消或缺少正式交回，本次分工未启动", nil
		}
		source, err := r.Turn(report.AuthorTurnID)
		if err != nil && !errors.Is(err, domain.NotFound) {
			return nil, "", err
		}
		if source.State != domain.RunSucceeded || source.CancelRequestedAt != nil {
			return nil, "依赖的交回未获有效终态，本次分工未启动", nil
		}
		ids = append(ids, report.ID)
	}
	if len(ids) != len(d.DependsOn) {
		return nil, "", nil
	}
	return ids, "", nil
}

func dependencyRecipients(r domain.Reader, m domain.Message, recipients []domain.ID) ([]domain.ID, []domain.RecipientDeliveryOutcome, error) {
	taskID := m.SubareaID
	if taskID == "" {
		taskID = m.TaskID
	}
	if taskID == "" || len(recipients) == 0 {
		return recipients, nil, nil
	}
	task, err := r.Task(m.Scope, taskID)
	if err != nil {
		return nil, nil, err
	}
	if task.Status != domain.TaskOpen || task.Assignment == nil {
		return recipients, nil, nil
	}
	waiting := map[domain.ID]bool{}
	if task.ActiveAttemptID == "" {
		queued, err := assignmentRequests(r, m.Scope, task.Assignment.ID)
		if err != nil {
			return nil, nil, err
		}
		for _, d := range queued {
			if d.Status == "queued" && len(d.DependsOn) > 0 {
				waiting[d.DelegateMemberID] = true
			}
		}
	} else {
		page, err := r.Delegations(m.Scope, taskID, domain.PageQuery{Limit: 100})
		if err != nil {
			return nil, nil, err
		}
		for _, d := range page.Items {
			if d.AssignmentID == task.Assignment.ID && d.TaskRevision == task.Revision && len(d.DependsOn) > 0 && d.WakeupState == domain.WakeupPending {
				waiting[d.DelegateMemberID] = true
			}
		}
		for _, d := range page.Items {
			if d.AssignmentID == task.Assignment.ID && d.TaskRevision == task.Revision && d.State == "running" {
				delete(waiting, d.DelegateMemberID)
			}
		}
	}
	if len(waiting) == 0 {
		return recipients, nil, nil
	}
	const reason = "收件人的分工正在等待依赖或排队，本次消息未投递。前序交回后将按原分工启动"
	if waiting[recipients[0]] && len(recipients) > 1 && discussionRequest(m) == privateDiscussion {
		return nil, recipientOutcomes(recipients, domain.DeliveryOutcomeTaskStateDisallowed, "私下讨论的接话人正在等待依赖，本次讨论未启动"), nil
	}
	var available, blocked []domain.ID
	for _, id := range recipients {
		if waiting[id] {
			blocked = append(blocked, id)
		} else {
			available = append(available, id)
		}
	}
	return available, recipientOutcomes(blocked, domain.DeliveryOutcomeTaskStateDisallowed, reason), nil
}
