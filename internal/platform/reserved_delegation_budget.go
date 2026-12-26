package platform

import (
	"errors"
	"slices"
	"strings"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/scheduler"
)

func reservedOwnerWork(r domain.Reader, activity domain.RootBudgetActivity, wake domain.Wakeup) (bool, error) {
	if wake.ID == "" || wake.State != domain.WakeupPending || wake.TaskID == "" || wake.AssignmentID == "" ||
		activity.Directed || activity.ActorID == "" || activity.RecipientID != wake.MemberID || activity.DeliveryID != wake.DeliveryID {
		return false, nil
	}
	id, direct := strings.CutPrefix(wake.Reason, delegationPrefix)
	author, final := strings.CutPrefix(string(wake.ID), domain.DelegationBatchIDPrefix)
	if !direct && !(final && wake.Reason == "delegation_report" && activity.ActorID == wake.MemberID) {
		return false, nil
	}
	if wake.DeliveryID != "" {
		prior, err := r.LastDeliveryTurn(wake.Scope, wake.DeliveryID)
		if err == nil {
			if prior.State != domain.RunNotStarted || prior.AcceptedAt != nil || prior.WakeupID != wake.ID || wake.RetryOfTurnID != prior.ID {
				return false, nil
			}
		} else if !errors.Is(err, domain.NotFound) {
			return false, err
		}
	}
	notice := rootBudgetNoticeID(activity.RootMessageID)
	if _, err := r.Message(wake.Scope, notice); err == nil {
		if elapsed, err := r.RootBudgetRuntimeNotice(wake.Scope, activity.RootMessageID, notice); err != nil || !elapsed {
			return false, err
		}
	} else if !errors.Is(err, domain.NotFound) {
		return false, err
	}
	if direct {
		d, err := r.Delegation(wake.Scope, domain.ID(id))
		if err != nil || d.Status != "active" || d.DeliveryID != wake.DeliveryID || d.TaskID != wake.TaskID || d.AssignmentID != wake.AssignmentID {
			return false, err
		}
		return readyOwnerSplit(d, activity), nil
	}
	task, err := r.Task(wake.Scope, wake.TaskID)
	if err != nil || task.Mandate == nil {
		return false, err
	}
	page, err := r.Delegations(wake.Scope, wake.TaskID, domain.PageQuery{Limit: 100})
	if err != nil {
		return false, err
	}
	for _, d := range page.Items {
		if d.AuthorTurnID != domain.ID(author) || d.OwnerMemberID != wake.MemberID || d.AssignmentID != wake.AssignmentID ||
			d.TaskRevision != task.Revision || d.MandateID != task.Mandate.ID || d.AuthorityGeneration != task.Mandate.AuthorityGeneration ||
			d.TurnID == "" || d.ExecutionState == domain.RunNotStarted || !scheduler.ProvenTerminal(d.ExecutionState) && !canSummarizeReport(d) {
			continue
		}
		split, err := r.RootBudgetActivity(wake.Scope, d.DeliveryID)
		if err != nil {
			return false, err
		}
		if split.RootMessageID == activity.RootMessageID && readyOwnerSplit(d, split) {
			return true, nil
		}
	}
	return false, nil
}

func readyOwnerSplit(d domain.WorkDelegation, activity domain.RootBudgetActivity) bool {
	return !activity.Directed && activity.DelegationDepth == 1 && activity.ActorID == d.AuthorID &&
		activity.RecipientID == d.DelegateMemberID && d.ParentDelegationID == "" && d.Depth == 1 &&
		d.DependencyFailure == "" && slices.Contains(d.DependsOn, domain.OwnerPrerequisite) &&
		len(d.PrerequisiteReportIDs) == len(d.DependsOn)
}
