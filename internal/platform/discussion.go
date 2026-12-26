package platform

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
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
	if err != nil || p.MaxInviteHops == 0 || p.DiscussionBudget == 0 {
		return false, err
	}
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
	if outcome != "" {
		recipients = nil
	} else {
		outcome = "scheduled"
		if partial {
			outcome = "wake_budget_partial"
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
		activity, stop, err := prepareRootBudgetEdge(tx, events, base, event.ActorID, recipient, sent.Message.TaskID, edge, p)
		if err != nil {
			return err
		}
		if stop != "" {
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
	}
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
		_, unavailable, err := s.chatRecipients(tx, setup, recipients)
		if err != nil {
			return err
		}
		if unavailable {
			return domain.Problem{Code: domain.Forbidden, Message: "未能联系指定成员，请检查频道名单和 Agent 状态，或选择其他可用成员"}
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
	if err != nil || seen || branch.Closed {
		return err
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
		if branch.Step < branch.TargetedWakes {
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
	if err != nil || seen {
		return err
	}
	event := discussionEvent(sent.Message, p, sent.Message.ID, t.DeliveryID, 1)
	event.TriggerMessageID = trigger.ID
	event.Route.TaskTurnID = taskTurn
	return startDiscussion(tx, events, sent, p, recipients, event, t.MemberID)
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
