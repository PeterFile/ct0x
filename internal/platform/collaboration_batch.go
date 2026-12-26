package platform

import (
	"errors"
	"fmt"
	"strings"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/scheduler"
)

type delegationOutcome struct {
	failed         bool
	missingHandoff bool
}

func settleDelegationBatches(tx domain.Transaction, events *[]domain.Event, turn domain.Turn, wake domain.Wakeup, state domain.RunState) error {
	if wake.TaskID == "" || scheduler.Active(state) {
		return nil
	}
	task, err := tx.Task(turn.Scope, wake.TaskID)
	if err != nil {
		return err
	}
	if task.Status == domain.TaskCompleted || task.Status == domain.TaskCancelled {
		return releaseTaskTeam(tx, events, turn.Scope, task.ID)
	}
	if task.Status != domain.TaskOpen || task.Assignment == nil || task.Mandate == nil ||
		task.Assignment.ID != wake.AssignmentID || task.Mandate.Status != domain.MandateActive {
		return nil
	}
	delegations, err := tx.Delegations(turn.Scope, task.ID, domain.PageQuery{Limit: 100})
	if err != nil {
		return err
	}
	if err := scheduleDelegationBatch(tx, events, turn, task, delegations.Items, delegationOutcome{}); err != nil {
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
	outcome := unfinishedDelegation(delegation, turn, delegations.Items)
	return scheduleDelegationBatch(tx, events, author, task, delegations.Items, outcome)
}

func settleSuppressedDelegation(tx domain.Transaction, events *[]domain.Event, w domain.Wakeup) error {
	id, direct := strings.CutPrefix(w.Reason, delegationPrefix)
	if !direct {
		var ok bool
		id, ok = strings.CutPrefix(w.Reason, delegationReportPrefix)
		if !ok {
			return nil
		}
	}
	d, err := tx.Delegation(w.Scope, domain.ID(id))
	if errors.Is(err, domain.NotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	task, err := tx.Task(w.Scope, w.TaskID)
	if err != nil {
		return err
	}
	if task.Status != domain.TaskOpen || task.Assignment == nil || task.Assignment.ID != w.AssignmentID || task.Mandate == nil || task.Mandate.Status != domain.MandateActive ||
		d.DelegateMemberID != w.MemberID || d.AssignmentID != w.AssignmentID || direct && d.DeliveryID != w.DeliveryID {
		return nil
	}
	author, err := tx.Turn(d.AuthorTurnID)
	if err != nil {
		return err
	}
	batch, err := tx.Delegations(w.Scope, w.TaskID, domain.PageQuery{Limit: 100})
	if err != nil {
		return err
	}
	return scheduleDelegationBatch(tx, events, author, task, batch.Items, delegationOutcome{failed: true})
}

func scheduleDelegationBatch(tx domain.Transaction, events *[]domain.Event, author domain.Turn, task domain.TaskDetails, delegations []domain.WorkDelegation, outcome delegationOutcome) error {
	if author.State != domain.RunSucceeded {
		return nil
	}
	id := domain.ID(domain.DelegationBatchIDPrefix + string(author.ID))
	if _, err := tx.Wakeup(id); !errors.Is(err, domain.NotFound) {
		return err
	}
	var reported, total int
	var parent domain.ID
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
		if d.Status == "suppressed" {
			outcome.failed = true
			continue
		}
		latest, err := tx.LastDeliveryTurn(author.Scope, d.DeliveryID)
		if err != nil && !errors.Is(err, domain.NotFound) {
			return err
		}
		if err == nil {
			terminal := unfinishedDelegation(d, latest, delegations)
			outcome.failed = outcome.failed || terminal.failed
			outcome.missingHandoff = outcome.missingHandoff || terminal.missingHandoff
		}
	}
	if total == 0 || (!outcome.failed && !outcome.missingHandoff && reported != total) {
		return nil
	}
	member, err := tx.Member(author.Scope, author.MemberID)
	if err != nil {
		return err
	}
	if member.Status != domain.MemberActive {
		return nil
	}
	p, err := policy(tx, author.Scope)
	if err != nil {
		return err
	}
	p = discussionPolicy(delegationPolicy(p, task))
	activity, stop, err := prepareRootBudgetChild(tx, events, author, author.MemberID, rootBudgetFollowup, p)
	if err != nil || stop.stopped() {
		return err
	}
	reason := "delegation_report"
	if parent != "" {
		reason = delegationReportPrefix + string(parent)
	}
	summary := fmt.Sprintf("委派结果已汇总，已交回 %d 项，共 %d 项。", reported, total)
	if outcome.failed {
		summary += "至少一项执行失败。"
	}
	if outcome.missingHandoff {
		summary += "有执行结束后缺少正式交回。"
	}
	if outcome.failed || outcome.missingHandoff {
		summary += "请核对未交付部分，重新分派或直接接手，完成集成验证后交回整体结果。"
		for _, d := range delegations {
			if d.AuthorTurnID == author.ID && d.AssignmentID == task.Assignment.ID && d.Status != "reported" {
				summary += "\n尚未交回：" + textExcerpt(d.Question, 500)
			}
		}
	}
	return enqueueTaskFollowup(tx, events, author, task, activity, id, reason, summary)
}

func unfinishedDelegation(d domain.WorkDelegation, t domain.Turn, delegations []domain.WorkDelegation) delegationOutcome {
	if d.Status == "reported" || scheduler.Active(t.State) {
		return delegationOutcome{}
	}
	if t.State != domain.RunSucceeded {
		return delegationOutcome{failed: true}
	}
	for _, child := range delegations {
		if child.ParentDelegationID == d.ID && child.AuthorTurnID == t.ID {
			return delegationOutcome{}
		}
	}
	return delegationOutcome{missingHandoff: true}
}
