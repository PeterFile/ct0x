package platform

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"agentworkspace/internal/domain"
)

const (
	discussionInvitation      = "discussion_invitation"
	discussionReply           = "discussion_reply"
	maxDiscussionParticipants = 5
)

func isDiscussionWake(reason string) bool {
	return reason == discussionInvitation || reason == discussionReply || strings.HasPrefix(reason, discussionFollowupPrefix)
}

func discussionPolicy(p domain.Policy) domain.Policy {
	if p.MaxInviteHops == 0 {
		p.MaxInviteHops = 2
	}
	if p.DiscussionBudget == 0 {
		p.DiscussionBudget = 4
	}
	return p
}

func discussionMember(p domain.Policy, m domain.Member) bool {
	return m.ID != "" && m.Status == domain.MemberActive && m.TaskID == "" && policyWorkerAllowed(p, m.ID)
}

func discussionRecipients(ids []domain.ID) []domain.ID {
	out := make([]domain.ID, 0, len(ids))
	seen := make(map[domain.ID]struct{}, len(ids))
	for _, id := range ids {
		if _, exists := seen[id]; !exists {
			seen[id] = struct{}{}
			out = append(out, id)
		}
	}
	return out
}

func validateDiscussionRecipients(r domain.Reader, scope domain.Scope, p domain.Policy, actor domain.ID, recipients []domain.ID) error {
	for _, id := range recipients {
		if id == "" || id == actor {
			return domain.Invalid
		}
		member, err := r.Member(scope, id)
		if errors.Is(err, domain.NotFound) {
			return domain.Forbidden
		}
		if err != nil {
			return err
		}
		if !discussionMember(p, member) {
			return domain.Forbidden
		}
	}
	return nil
}

func beginUserDiscussion(tx domain.Transaction, events *[]domain.Event, sent *domain.MessageResult, recipients []domain.ID) (bool, error) {
	recipients = discussionRecipients(recipients)
	if len(recipients) < 2 {
		return false, nil
	}
	m := sent.Message
	p, err := policy(tx, m.Scope)
	if err != nil {
		return false, err
	}
	p = discussionPolicy(p)
	if err := validateDiscussionRecipients(tx, m.Scope, p, domain.LocalUser, recipients); err != nil {
		return true, err
	}
	event := discussionEvent(m, p, m.ID, "", 1)
	event.TriggerMessageID = m.ID
	return true, startDiscussion(tx, events, sent, p, recipients, event, recipients[0])
}

func startDiscussion(tx domain.Transaction, events *[]domain.Event, sent *domain.MessageResult, p domain.Policy, recipients []domain.ID, event domain.DiscussionEvent, anchor domain.ID) error {
	m := sent.Message
	d := domain.Discussion{Scope: m.Scope, OriginMessageID: m.ID, RootInviterID: anchor, MaxInviteHops: p.MaxInviteHops,
		MaxTargetedWakes: p.DiscussionBudget, CreatedAt: m.CreatedAt}
	if err := tx.InsertDiscussion(d); err != nil {
		return err
	}
	return sendDiscussionEvent(tx, events, sent, event, recipients, p, p.DiscussionBudget, "", "")
}

func discussionEvent(m domain.Message, p domain.Policy, origin, parent domain.ID, depth int) domain.DiscussionEvent {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.Join(strings.Fields(m.Content), " "))))
	return domain.DiscussionEvent{Scope: m.Scope, OriginMessageID: origin, MessageID: m.ID, SourceMessageID: m.ID,
		ActorID: m.SenderID, CreatedAt: m.CreatedAt, Route: &domain.DiscussionRoute{ParentDeliveryID: parent,
			Depth: depth, PolicyID: p.ID, PolicyRevision: p.Revision, BodyFingerprint: hex.EncodeToString(sum[:])}}
}

func sendDiscussionEvent(tx domain.Transaction, events *[]domain.Event, sent *domain.MessageResult, event domain.DiscussionEvent,
	recipients []domain.ID, p domain.Policy, limit int, fallback domain.ID, outcome string) error {
	requested := recipients
	base := domain.RootBudgetActivity{Scope: event.Scope, RootMessageID: event.TriggerMessageID}
	if event.Route.ParentDeliveryID != "" && (len(recipients) != 0 || outcome == "hop_limit" || outcome == "wake_budget") {
		var err error
		base, err = tx.RootBudgetActivity(event.Scope, event.Route.ParentDeliveryID)
		if err != nil {
			return err
		}
	}
	if outcome == "" && event.ActorID != domain.LocalUser && len(recipients) > 0 {
		participants, err := tx.DiscussionParticipants(event.Scope, base.RootMessageID)
		if err != nil {
			return err
		}
		group := append(participants, event.ActorID)
		if len(discussionRecipients(append(group, recipients...))) > max(maxDiscussionParticipants, len(participants)) {
			return domain.Problem{Code: domain.Invalid, Message: "自动讨论含接话人最多五位成员，请减少收件人或直接回应已有观点"}
		}
	}
	var failStatus domain.DeliveryOutcomeStatus
	var failReason string
	if outcome != "" && len(requested) > 0 {
		failStatus, failReason = discussionOutcomeFailure(outcome)
		if outcome == "wake_budget" {
			notice, err := tx.Message(event.Scope, rootBudgetNoticeID(base.RootMessageID))
			if err == nil {
				failStatus = domain.DeliveryOutcomeCircuitOpen
				if notice.Content != "" {
					failReason = notice.Content
				} else {
					failReason = "本次请求已触发协作熔断，已停止安排新的活动"
				}
			} else if !errors.Is(err, domain.NotFound) {
				return err
			}
		}
	}
	if outcome == "hop_limit" || outcome == "wake_budget" {
		reason := "定向唤醒次数已达上限"
		if outcome == "hop_limit" {
			reason = "讨论接力已达上限"
		}
		if err := recordDiscussionBudgetStop(tx, events, base, sent.Message, reason); err != nil {
			return err
		}
	}
	partial := outcome == "" && len(recipients) > limit
	var truncated []domain.ID
	if outcome != "" {
		recipients = nil
		if len(requested) > 0 {
			sent.DeliveryOutcomes = recipientOutcomes(requested, failStatus, failReason)
		}
	} else {
		outcome = "scheduled"
		if partial {
			outcome = "wake_budget_partial"
			truncated = recipients[limit:]
			recipients = recipients[:limit]
		}
	}
	event.Kind, event.RecipientID = domain.DiscussionReply, fallback
	reason, edge := discussionInvitation, rootBudgetDiscussion
	if sent.Message.Background && event.RelatedInvitationID != "" {
		reason, edge = discussionReply, rootBudgetFollowup
	}
	var targets map[domain.ID]activeDelegate
	if reason == discussionInvitation && !sent.Message.Background {
		var err error
		targets, err = activeDelegates(tx, sent.Message.Scope, followupTask(sent.Message.TaskID, sent.Message.SubareaID), recipients)
		if err != nil {
			return err
		}
	}
	for _, recipient := range recipients {
		activity, stop, err := prepareRootBudgetEdge(tx, events, base, event.ActorID, recipient, domain.Wakeup{TaskID: sent.Message.TaskID}, edge, p)
		if err != nil {
			return err
		}
		if stop.stopped() {
			sent.DeliveryOutcomes = append(sent.DeliveryOutcomes, domain.RecipientDeliveryOutcome{
				RecipientMemberID: recipient,
				Status:            stop.status,
				Reason:            stop.reason,
			})
			if event.DeliveryID == "" {
				outcome = "wake_budget"
			} else {
				outcome = "wake_budget_partial"
			}
			continue
		}
		d, err := enqueueFollowup(tx, events, sent.Message, recipient, reason, targets[recipient])
		if err != nil {
			return err
		}
		if err := bindRootBudgetDelivery(tx, activity, d); err != nil {
			return err
		}
		if event.DeliveryID == "" {
			event.RecipientID, event.DeliveryID = recipient, d.ID
			if reason == discussionInvitation {
				event.Kind = domain.DiscussionInvite
			}
			if outcome == "wake_budget" {
				outcome = "wake_budget_partial"
			}
		}
		sent.Deliveries = append(sent.Deliveries, d)
		sent.DeliveryOutcomes = append(sent.DeliveryOutcomes, targets[recipient].deliveryOutcome(d))
	}
	sent.DeliveryOutcomes = append(sent.DeliveryOutcomes, recipientOutcomes(truncated, domain.DeliveryOutcomeBudgetExhausted, "定向唤醒次数已达上限")...)
	sent.DeliveryNotice = summarizeDeliveryNotice(sent.DeliveryOutcomes)
	if partial {
		if err := recordDiscussionBudgetStop(tx, events, base, sent.Message, "定向唤醒次数已达上限"); err != nil {
			return err
		}
	}
	if event.RelatedInvitationID == "" && event.DeliveryID == "" {
		event.Kind, event.RecipientID = domain.DiscussionResolve, ""
	}
	event.Route.Outcome = outcome
	return tx.InsertDiscussionEvent(event)
}

func (s *Service) routeDiscussionTurn(tx domain.Transaction, events *[]domain.Event, t domain.Turn, sent *domain.MessageResult, recipients []domain.ID) error {
	scope := t.Scope
	if sent.Message.Scope != scope || sent.Message.SenderID != t.MemberID {
		return domain.Forbidden
	}
	w, err := tx.Wakeup(t.WakeupID)
	if err != nil {
		return err
	}
	if w.State != domain.WakeupClaimed || w.MemberID != t.MemberID || w.DeliveryID != t.DeliveryID || w.Scope != scope {
		return domain.Forbidden
	}
	setup, err := s.channelSetup(tx, scope)
	if err != nil {
		return err
	}
	p := discussionPolicy(setup.policy)
	actor, err := tx.Member(scope, t.MemberID)
	if err != nil {
		return err
	}
	if len(recipients) != 0 {
		if actor.Status != domain.MemberActive || !policyWorkerAllowed(p, actor.ID) ||
			(actor.TaskID != "" && actor.TaskID != w.TaskID) {
			return domain.Problem{Code: domain.Forbidden, Message: "当前成员无权定向发言，请核对频道名单和任务范围"}
		}
		if slices.Contains(recipients, actor.ID) || slices.Contains(recipients, "") {
			return domain.Invalid
		}
		available, unavailable, err := s.chatRecipients(tx, setup, recipients)
		if err != nil {
			return err
		}
		if unavailable {
			var positions []string
			for i, id := range recipients {
				if !slices.Contains(available, id) {
					positions = append(positions, fmt.Sprint(i+1))
				}
			}
			return domain.Problem{Code: domain.Forbidden, Message: "第 " + strings.Join(positions, "、") + " 位收件人不可用，本次消息未投递。请核对频道名单和成员状态后重试"}
		}
	}
	recipients, blocked, err := dependencyRecipients(tx, sent.Message, recipients)
	if err != nil {
		return err
	}
	if len(blocked) > 0 {
		defer func() {
			sent.DeliveryOutcomes = append(sent.DeliveryOutcomes, blocked...)
			sent.DeliveryNotice = summarizeDeliveryNotice(sent.DeliveryOutcomes)
		}()
		if len(recipients) == 0 {
			return nil
		}
	}
	branch, err := tx.DiscussionBranch(scope, t.DeliveryID, t.MemberID)
	if err != nil && !errors.Is(err, domain.NotFound) {
		return err
	}
	if errors.Is(err, domain.NotFound) {
		if len(recipients) == 0 {
			return nil
		}
		return beginMemberDiscussion(tx, events, t, w, sent, p, recipients)
	}
	seen, err := tx.DiscussionHasFollowup(scope, t.DeliveryID)
	if err != nil {
		return err
	}
	if seen || branch.Closed {
		stopDiscussionDelivery(sent, recipients, seen)
		return nil
	}

	event := discussionEvent(sent.Message, p, branch.OriginMessageID, t.DeliveryID, branch.Depth+1)
	event.RelatedInvitationID = branch.MessageID
	remaining := min(branch.MaxTargetedWakes, p.DiscussionBudget) - branch.TargetedWakes
	outcome := ""
	switch {
	case !discussionMember(p, actor) || !discussionPolicyMatches(branch, p):
		outcome = "policy_changed"
	case len(recipients) == 0:
		outcome = "no_followup"
	case sent.Message.Background:
		if branch.Depth != 1 || len(recipients) != 1 || recipients[0] != branch.RootInviterID {
			return domain.Forbidden
		}
		barrier, err := tx.PrivateDiscussionBarrier(scope, branch.OriginMessageID, t.DeliveryID)
		if err != nil {
			return err
		}
		if barrier.ReplyScheduled || barrier.WaitingInvitees > 0 {
			outcome = "collecting"
		}
		remaining = 1
	case event.Route.Depth > min(branch.MaxInviteHops, p.MaxInviteHops):
		outcome = "hop_limit"
	case remaining <= 0:
		outcome = "wake_budget"
	default:
		repeated, err := tx.DiscussionFingerprintSeen(scope, branch.OriginMessageID, event.Route.BodyFingerprint)
		if err != nil {
			return err
		}
		if repeated {
			outcome = "repeated"
		}
	}
	fallback := branch.ActorID
	if fallback == domain.LocalUser || fallback == domain.Platform || fallback == "" {
		fallback = branch.RootInviterID
	}
	if err := sendDiscussionEvent(tx, events, sent, event, recipients, p, remaining, fallback, outcome); err != nil {
		return err
	}
	if outcome != "hop_limit" && outcome != "wake_budget" {
		return nil
	}
	return tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: scope, ActorID: domain.Platform, Type: "discussion_budget_exhausted",
		EntityType: "turn", EntityID: t.ID, Payload: auditPayload(map[string]any{"discussion_origin": branch.OriginMessageID,
			"targeted_wakes": branch.TargetedWakes, "reason": outcome}), CreatedAt: sent.Message.CreatedAt})
}

func beginMemberDiscussion(tx domain.Transaction, events *[]domain.Event, t domain.Turn, w domain.Wakeup, sent *domain.MessageResult, p domain.Policy, recipients []domain.ID) error {
	if isDiscussionWake(w.Reason) {
		return domain.Forbidden
	}
	delivery, err := tx.Delivery(t.Scope, t.DeliveryID)
	if err != nil {
		return err
	}
	if delivery.RecipientMemberID != t.MemberID {
		return domain.Forbidden
	}
	trigger, err := tx.Message(t.Scope, delivery.MessageID)
	if err != nil {
		return err
	}
	var taskTurn domain.ID
	if w.TaskID != "" {
		if w.AttemptID == "" || w.AssignmentID == "" {
			return domain.Forbidden
		}
		taskTurn = t.ID
	} else if trigger.SourceKind != domain.SourceUser || trigger.SenderID != domain.LocalUser {
		return domain.Forbidden
	}
	seen, err := tx.DiscussionHasFollowup(t.Scope, t.DeliveryID)
	if err != nil {
		return err
	}
	if seen {
		stopDiscussionDelivery(sent, recipients, true)
		return nil
	}
	event := discussionEvent(sent.Message, p, sent.Message.ID, t.DeliveryID, 1)
	event.TriggerMessageID = trigger.ID
	event.Route.TaskTurnID = taskTurn
	return startDiscussion(tx, events, sent, p, recipients, event, t.MemberID)
}

func unblockPrivateDiscussion(tx domain.Transaction, events *[]domain.Event, wake domain.Wakeup) error {
	branch, err := tx.DiscussionBranch(wake.Scope, wake.DeliveryID, wake.MemberID)
	if errors.Is(err, domain.NotFound) || errors.Is(err, domain.Invalid) || errors.Is(err, domain.PreconditionFailed) {
		return nil
	}
	if err != nil || branch.Depth != 1 {
		return err
	}
	origin, err := tx.Message(wake.Scope, branch.OriginMessageID)
	if errors.Is(err, domain.NotFound) {
		return nil
	}
	if err != nil || !origin.Background || origin.QuotedSourceKind != domain.SourceUser {
		return err
	}
	seen, err := tx.DiscussionHasFollowup(wake.Scope, wake.DeliveryID)
	if err != nil || seen {
		return err
	}
	barrier, err := tx.PrivateDiscussionBarrier(wake.Scope, branch.OriginMessageID, wake.DeliveryID)
	if err != nil || barrier.WaitingInvitees > 0 || barrier.ReplyScheduled || barrier.ExplicitlyClosed {
		return err
	}
	p, err := policy(tx, wake.Scope)
	if err != nil {
		return err
	}
	p = discussionPolicy(p)
	if !discussionPolicyMatches(branch, p) {
		return nil
	}
	ok, err := discussionTaskCurrent(tx, branch.Discussion)
	if err != nil || !ok {
		return err
	}
	inviter, err := tx.Member(wake.Scope, branch.RootInviterID)
	if errors.Is(err, domain.NotFound) {
		return nil
	}
	if err != nil || !discussionMember(p, inviter) {
		return err
	}
	content := "部分受邀成员未能完成私下回复，请基于已收到的成员意见汇总最终结论。"
	if barrier.RepliesCount == 0 {
		content = "受邀成员未能完成私下回复，请直接向用户给出你的最终结论。"
	}
	msg := quotedMessage(wake.Scope, wake.MemberID, domain.SourcePlatform, content, origin)
	msg.Background = true
	msg.RecipientMemberIDs = []domain.ID{branch.RootInviterID}
	msg, err = tx.InsertMessage(msg)
	if err != nil {
		return err
	}
	sent := domain.MessageResult{Message: msg}
	event := discussionEvent(msg, p, branch.OriginMessageID, wake.DeliveryID, branch.Depth+1)
	event.RelatedInvitationID = branch.MessageID
	return sendDiscussionEvent(tx, events, &sent, event, []domain.ID{branch.RootInviterID}, p, 1, branch.RootInviterID, "")
}

func discussionPolicyMatches(branch domain.DiscussionBranch, p domain.Policy) bool {
	return !branch.Versioned || (branch.PolicyID == p.ID && branch.PolicyRevision == p.Revision)
}

func discussionTaskCurrent(r domain.Reader, d domain.Discussion) (bool, error) {
	if d.TaskTurnID == "" {
		return true, nil
	}
	attempt, err := r.TurnAttempt(d.TaskTurnID)
	if errors.Is(err, domain.NotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if attempt.ProjectID != d.ProjectID || attempt.ChannelID != d.ChannelID ||
		attempt.CancelRequestedAt != nil || attempt.State == domain.RunUnknown || attempt.State == domain.RunNotStarted {
		return false, nil
	}
	task, err := r.Task(d.Scope, attempt.TaskID)
	if errors.Is(err, domain.NotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if task.Revision != attempt.TaskRevision || task.Status != domain.TaskOpen ||
		task.Assignment == nil || task.Mandate == nil || task.Assignment.ID != attempt.AssignmentID ||
		task.Assignment.MemberID != d.RootInviterID || task.Assignment.MandateID != task.Mandate.ID {
		return false, nil
	}
	_, err = taskAuthority(r, d.Scope, task)
	if errors.Is(err, domain.Forbidden) || errors.Is(err, domain.NotFound) || errors.Is(err, domain.PreconditionFailed) {
		return false, nil
	}
	return err == nil, err
}

func discussionWakeAllowed(r domain.Reader, w domain.Wakeup) (bool, error) {
	if w.TaskID != "" && queuedDelegateTurn(w.Reason) == "" {
		return false, nil
	}
	member, err := r.Member(w.Scope, w.MemberID)
	if errors.Is(err, domain.NotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	p, err := policy(r, w.Scope)
	p = discussionPolicy(p)
	if err != nil || !discussionMember(p, member) {
		return false, err
	}
	branch, err := r.DiscussionBranch(w.Scope, w.DeliveryID, w.MemberID)
	if errors.Is(err, domain.NotFound) || errors.Is(err, domain.Invalid) || errors.Is(err, domain.PreconditionFailed) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if branch.Closed || !discussionPolicyMatches(branch, p) ||
		w.Reason != discussionReply && branch.Depth > min(branch.MaxInviteHops, p.MaxInviteHops) ||
		branch.TargetedWakes > min(branch.MaxTargetedWakes, p.DiscussionBudget) {
		return false, nil
	}
	return discussionTaskCurrent(r, branch.Discussion)
}

func checkDiscussionWake(r domain.Reader, w domain.Wakeup) error {
	allowed, err := discussionWakeAllowed(r, w)
	if err != nil {
		return err
	}
	if !allowed {
		return domain.Problem{Code: domain.Forbidden, Message: "讨论成员、任务版本或频道策略已变化"}
	}
	return nil
}
