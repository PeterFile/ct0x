package platform

import (
	"fmt"
	"slices"
	"strings"

	"agentworkspace/internal/domain"
)

func deliveredOutcome(d domain.Delivery) domain.RecipientDeliveryOutcome {
	return domain.RecipientDeliveryOutcome{
		RecipientMemberID: d.RecipientMemberID,
		Status:            domain.DeliveryOutcomeDelivered,
		DeliveryID:        d.ID,
	}
}

func recipientOutcomes(recipients []domain.ID, status domain.DeliveryOutcomeStatus, reason string) []domain.RecipientDeliveryOutcome {
	if len(recipients) == 0 {
		return nil
	}
	out := make([]domain.RecipientDeliveryOutcome, 0, len(recipients))
	for _, recipient := range recipients {
		out = append(out, domain.RecipientDeliveryOutcome{
			RecipientMemberID: recipient,
			Status:            status,
			Reason:            reason,
		})
	}
	return out
}

func unavailableRecipients(requested, available []domain.ID, reason string) []domain.RecipientDeliveryOutcome {
	var out []domain.RecipientDeliveryOutcome
	for _, id := range requested {
		if !slices.Contains(available, id) {
			out = append(out, domain.RecipientDeliveryOutcome{RecipientMemberID: id, Status: domain.DeliveryOutcomeRecipientUnavailable, Reason: reason})
		}
	}
	return out
}

func stopDiscussionDelivery(sent *domain.MessageResult, recipients []domain.ID, duplicate bool) {
	status, reason := domain.DeliveryOutcomeBranchClosed, "当前讨论分支已结束，无法继续定向投递"
	if duplicate {
		status, reason = domain.DeliveryOutcomeDuplicateInTurn, "本轮已发起过定向讨论。请在一次 send_message 中列出全部收件人或等待下轮"
	}
	sent.DeliveryOutcomes = recipientOutcomes(recipients, status, reason)
	sent.DeliveryNotice = summarizeDeliveryNotice(sent.DeliveryOutcomes)
}

func summarizeDeliveryNotice(outcomes []domain.RecipientDeliveryOutcome) string {
	var delivered, failed int
	var reasons []string
	for _, o := range outcomes {
		switch o.Status {
		case domain.DeliveryOutcomeDelivered, domain.DeliveryOutcomeQueued, domain.DeliveryOutcomeSteered:
			delivered++
			continue
		case domain.DeliveryOutcomeCollecting:
		default:
			failed++
		}
		if reason := strings.TrimSpace(o.Reason); reason != "" && !slices.Contains(reasons, reason) {
			reasons = append(reasons, reason)
		}
	}
	if failed == 0 {
		return strings.Join(reasons, "；")
	}
	summary := fmt.Sprintf("本次消息未能送达任何目标成员（共 %d 位未送达）", failed)
	if delivered > 0 {
		summary = fmt.Sprintf("部分收件人未能送达（已送达 %d 位，未送达 %d 位）", delivered, failed)
	}
	if len(reasons) > 0 {
		summary += "。" + strings.Join(reasons, "；")
	}
	return summary
}

func discussionOutcomeFailure(outcome string) (domain.DeliveryOutcomeStatus, string) {
	switch outcome {
	case "policy_changed":
		return domain.DeliveryOutcomePolicyChanged, "频道讨论策略或成员权限已变化，本次定向投递已停止"
	case "collecting":
		return domain.DeliveryOutcomeCollecting, "已记录私下意见，正在等待其他受邀成员回复后再唤醒发起人"
	case "hop_limit":
		return domain.DeliveryOutcomeHopLimit, "讨论接力已达上限"
	case "wake_budget":
		return domain.DeliveryOutcomeBudgetExhausted, "定向唤醒次数已达上限"
	case "repeated":
		return domain.DeliveryOutcomeRepeated, "讨论中已出现相同内容，已跳过重复定向投递"
	default:
		return domain.DeliveryOutcomeFailed, "本次定向投递未能安排"
	}
}

func routeDeliveryOutcomes(intent domain.DispatchIntent, status domain.MessageRouteStatus, detail string, deliveries []domain.Delivery, outcomes []domain.RecipientDeliveryOutcome) []domain.RecipientDeliveryOutcome {
	if len(outcomes) == 0 {
		for _, d := range deliveries {
			outcomes = append(outcomes, deliveredOutcome(d))
		}
	}
	if intent.Input == nil || len(intent.Input.RecipientMemberIDs) == 0 {
		return outcomes
	}
	result, reason := domain.DeliveryOutcomeFailed, detail
	switch {
	case status == domain.MessageRouteClarification:
		result = domain.DeliveryOutcomeAwaitingDecision
	case status == domain.MessageRouteResolved && (intent.RouteKind == "task_continue" || intent.RouteKind == "task_supplement"):
		result, reason = domain.DeliveryOutcomeQueued, "已作为任务输入交给负责人"
	case status == domain.MessageRouteUnavailable && len(outcomes) > 0:
		reason = "其他指定成员不可用，整组消息未投递"
	case status == domain.MessageRouteUnavailable && (intent.Input.TaskID != "" || intent.Input.SubareaID != ""):
		result = domain.DeliveryOutcomeTaskStateDisallowed
	}
	for _, id := range intent.Input.RecipientMemberIDs {
		if !slices.ContainsFunc(outcomes, func(o domain.RecipientDeliveryOutcome) bool { return o.RecipientMemberID == id }) {
			outcomes = append(outcomes, domain.RecipientDeliveryOutcome{RecipientMemberID: id, Status: result, Reason: reason})
		}
	}
	return outcomes
}
