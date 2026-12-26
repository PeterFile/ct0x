package platform

import (
	"errors"
	"fmt"
	"slices"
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
	return settleDelegationAuthors(tx, events, task, turn, wake, false)
}

func settleSuppressedDelegation(tx domain.Transaction, events *[]domain.Event, w domain.Wakeup) error {
	if author, ok := strings.CutPrefix(string(w.ID), domain.DelegationInterimIDPrefix); ok && w.Reason == "delegation_report" {
		task, err := tx.Task(w.Scope, w.TaskID)
		if err != nil || task.Status != domain.TaskOpen || task.Assignment == nil || task.Mandate == nil || task.Assignment.ID != w.AssignmentID {
			return err
		}
		return suppressOwnerDependencies(tx, events, task, domain.ID(author))
	}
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
	return settleDelegationAuthors(tx, events, task, domain.Turn{}, w, true)
}

func settleDelegationAuthors(tx domain.Transaction, events *[]domain.Event, task domain.TaskDetails, turn domain.Turn, wake domain.Wakeup, suppressed bool) error {
	delegations, err := settlePrerequisites(tx, events, task)
	if err != nil {
		return err
	}
	var seen []domain.ID
	for _, d := range delegations {
		if d.AssignmentID != task.Assignment.ID || d.TaskRevision != task.Revision || slices.Contains(seen, d.AuthorTurnID) {
			continue
		}
		seen = append(seen, d.AuthorTurnID)
		author, err := tx.Turn(d.AuthorTurnID)
		if err != nil {
			return err
		}
		var outcome delegationOutcome
		for _, item := range delegations {
			if item.AuthorTurnID == author.ID && wake.Reason == delegationReportPrefix+string(item.ID) {
				if suppressed {
					outcome.failed = true
				} else {
					outcome = unfinishedDelegation(item, turn, delegations)
				}
			}
		}
		if err := scheduleDelegationBatch(tx, events, author, task, delegations, outcome); err != nil {
			return err
		}
	}
	return nil
}

func canSummarizeReport(d domain.WorkDelegation) bool {
	return d.Status == "reported" && (d.ExecutionState == domain.RunRunning || d.ExecutionState == domain.RunStarting || d.ExecutionState == domain.RunSucceeded)
}

func scheduleDelegationBatch(tx domain.Transaction, events *[]domain.Event, author domain.Turn, task domain.TaskDetails, delegations []domain.WorkDelegation, outcome delegationOutcome) error {
	if author.State != domain.RunSucceeded {
		if author.State != domain.RunAborted {
			return nil
		}
		switched, err := tx.ExecutorSwitchOwner(task, author.ID)
		if err != nil || !switched {
			return err
		}
	}
	id := domain.ID(domain.DelegationBatchIDPrefix + string(author.ID))
	if _, err := tx.Wakeup(id); !errors.Is(err, domain.NotFound) {
		return err
	}
	var reported, total, pending int
	var waitingOwner, running bool
	var parent domain.ID
	for _, d := range delegations {
		if d.AuthorTurnID != author.ID || d.AssignmentID != task.Assignment.ID {
			continue
		}
		parent = d.ParentDelegationID
		total++
		if d.Status == domain.DelegationWaiting {
			waitingOwner = waitingOwner || slices.Contains(d.DependsOn, domain.OwnerPrerequisite)
			pending++
			continue
		}
		if d.RetryPending() {
			pending++
			running = true
			continue
		}
		if canSummarizeReport(d) {
			reported++
			running = running || scheduler.Active(d.ExecutionState)
			continue
		}
		if d.Status == "reported" {
			if scheduler.Active(d.ExecutionState) {
				pending++
				running = true
				continue
			}
			outcome.failed = true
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
			if terminal.failed || terminal.missingHandoff {
				continue
			}
		}
		running = true
		pending++
	}
	if total == 0 {
		return nil
	}
	interim := domain.ID(domain.DelegationInterimIDPrefix + string(author.ID))
	if pending > 0 {
		if waitingOwner && running || !waitingOwner && !outcome.failed && !outcome.missingHandoff {
			return nil
		}
		if parent == "" {
			id = interim
			if _, err := tx.Wakeup(id); !errors.Is(err, domain.NotFound) {
				return err
			}
		}
	} else if prior, err := tx.Wakeup(interim); err == nil && prior.State == domain.WakeupPending {
		if err := suppressWake(tx, events, prior); err != nil {
			return err
		}
	} else if err != nil && !errors.Is(err, domain.NotFound) {
		return err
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
	reason := "delegation_report"
	if parent != "" {
		reason = delegationReportPrefix + string(parent)
	}
	summary := fmt.Sprintf("委派结果已汇总，已交回 %d 项，共 %d 项。", reported, total)
	if waitingOwner {
		summary += " 下游委派正在等待负责人产出。请整合已交回的工作，准备好可用版本后调用 handback_work，设置 outcome=partial 和 ready_for_dependents=true，说明产物位置和使用方法，然后结束本轮。无法提供时说明阻塞原因。"
	}
	if outcome.failed {
		summary += "至少一项执行失败。"
	}
	if outcome.missingHandoff {
		summary += "有执行结束后缺少正式交回。"
	}
	if outcome.failed || outcome.missingHandoff {
		summary += "请核对未交付部分，重新分派或直接接手，完成集成验证后交回整体结果。"
		for _, d := range delegations {
			if d.AuthorTurnID == author.ID && d.AssignmentID == task.Assignment.ID && !canSummarizeReport(d) {
				summary += "\n尚未交回：" + textExcerpt(d.Question, 500)
				if d.DependencyFailure != "" {
					summary += "（" + d.DependencyFailure + "）"
				}
			}
		}
	}
	stop, err := enqueueTaskFollowup(tx, events, author, task, p, id, reason, summary)
	if err == nil && stop.stopped() && waitingOwner {
		return suppressOwnerDependencies(tx, events, task, author.ID)
	}
	return err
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
