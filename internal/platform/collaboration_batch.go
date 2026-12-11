package platform

import (
	"errors"
	"fmt"
	"strings"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/scheduler"
)

const delegationBatchIDPrefix = "delegation-batch-"

func settleDelegationBatches(tx domain.Transaction, events *[]domain.Event, turn domain.Turn, wake domain.Wakeup, state domain.RunState) error {
	if wake.TaskID == "" || scheduler.Active(state) {
		return nil
	}
	task, err := tx.Task(turn.Scope, wake.TaskID)
	if err != nil {
		return err
	}
	if task.Status != domain.TaskOpen || task.Assignment == nil || task.Mandate == nil ||
		task.Assignment.ID != wake.AssignmentID || task.Mandate.Status != domain.MandateActive {
		return nil
	}
	delegations, err := tx.Delegations(turn.Scope, task.ID, domain.PageQuery{Limit: 100})
	if err != nil {
		return err
	}
	if err := scheduleDelegationBatch(tx, events, turn, task, delegations.Items, false); err != nil {
		return err
	}
	d, ok := strings.CutPrefix(wake.Reason, delegationPrefix)
	if !ok {
		d, ok = strings.CutPrefix(wake.Reason, delegationReportPrefix)
	}
	if !ok {
		return nil
	}
	delegation, err := tx.Delegation(turn.Scope, domain.ID(d))
	if err != nil {
		return err
	}
	author, err := tx.Turn(delegation.AuthorTurnID)
	if err != nil {
		return err
	}
	failed := state != domain.RunSucceeded && delegation.Status != "reported"
	return scheduleDelegationBatch(tx, events, author, task, delegations.Items, failed)
}

func scheduleDelegationBatch(tx domain.Transaction, events *[]domain.Event, author domain.Turn, task domain.TaskDetails, delegations []domain.WorkDelegation, observedFailure bool) error {
	if scheduler.Active(author.State) {
		return nil
	}
	id := domain.ID(delegationBatchIDPrefix + string(author.ID))
	if _, err := tx.Wakeup(id); !errors.Is(err, domain.NotFound) {
		return err
	}
	var reported, total int
	var parent domain.ID
	failed := observedFailure
	for _, d := range delegations {
		if d.AuthorTurnID != author.ID || d.AssignmentID != task.Assignment.ID {
			continue
		}
		parent = d.ParentDelegationID
		total++
		if d.Status == "reported" {
			reported++
			continue
		}
		latest, err := tx.LastDeliveryTurn(author.Scope, d.DeliveryID)
		if err != nil && !errors.Is(err, domain.NotFound) {
			return err
		}
		if err == nil && !scheduler.Active(latest.State) && latest.State != domain.RunSucceeded {
			failed = true
		}
	}
	if total == 0 || (!failed && reported != total) {
		return nil
	}
	member, err := tx.Member(author.Scope, author.MemberID)
	if err != nil {
		return err
	}
	if member.Status != domain.MemberActive {
		return nil
	}
	reason := "delegation_report"
	if parent != "" {
		reason = delegationReportPrefix + string(parent)
	}
	summary := fmt.Sprintf("委派结果已汇总，已交回 %d 项，共 %d 项。", reported, total)
	if failed {
		summary += "至少一项执行失败。"
	}
	message, err := recordTaskMessage(tx, events, author.Scope, task.ID, domain.Platform, domain.SourcePlatform, summary)
	if err != nil {
		return err
	}
	delivery := domain.Delivery{ID: newID(), Scope: author.Scope, MessageID: message.ID, RecipientMemberID: author.MemberID,
		State: domain.DeliveryQueued, CreatedAt: now()}
	if err := tx.InsertDelivery(delivery); err != nil {
		return err
	}
	if err := tx.SaveWakeup(domain.Wakeup{ID: id, Scope: author.Scope, DeliveryID: delivery.ID, MemberID: author.MemberID,
		TaskID: task.ID, AssignmentID: task.Assignment.ID, Reason: reason, State: domain.WakeupPending,
		CreatedAt: delivery.CreatedAt, UpdatedAt: delivery.CreatedAt}); err != nil {
		return err
	}
	emit(events, domain.EventDelivery, author.Scope, delivery.ID)
	emit(events, domain.EventTask, author.Scope, task.ID)
	return nil
}
