package platform

import (
	"regexp"
	"slices"
	"strings"

	"agentworkspace/internal/domain"
)

type discussionStage uint8

const (
	publicChat discussionStage = iota
	openDiscussion
	privateDiscussion
	reviewOpinion
	summarizeDiscussion
)

var discussRequest = regexp.MustCompile(`^` + currentWorkPrefix + `(?:麻烦|让)?(?:你们(?:两个|俩|两位)?|大家|两位|我们|咱们|你(?:和|与|跟)[^，。？！,?!\s]{1,24}?)?` +
	`(?:请|先|自己|一起|共同|互相|相互|[只仅]|私下|在?后台|内部|公开|在群里|再|来|\s)*(?:讨论|商量|探讨|交流|聊聊|discuss\b)`)
var soloChat = regexp.MustCompile(`^` + currentWorkPrefix + `(?:麻烦|请|先|自己|再|来|\s)*聊聊$`)
var privateRequest = regexp.MustCompile(`(?:私下|后台|内部)(?:先|再|一起|互相|共同|\s)*(?:讨论|商量|探讨|交流|聊聊)|[只仅](?:需|要|用|想|把)?(?:告诉我|给我|发我|汇报|看|说|发|展示|公布|回复|提供)?(?:最后的?|最终的?)?(?:结论|结果|共识)|(?:不要|不必|不用|别)(?:展示|发|公开|转述)(?:讨论)?过程|\bprivately\b`)
var separateOpinions = regexp.MustCompile(`分别|各自|各说|各写|各发|逐个发言`)
var pastDiscussion = regexp.MustCompile(`^(?:了|过|的|完了吗|记录|历史|结果|结论|内容|过程|情况|得|到哪|什么|吗|区|组|会)`)

func (stage discussionStage) canSend() bool {
	return stage != summarizeDiscussion
}

func (stage discussionStage) canAsk() bool {
	return stage == publicChat || stage == openDiscussion
}

func discussionReplySource(r domain.Reader, turn domain.Turn, trigger domain.ID) (domain.ID, error) {
	root, err := r.RootBudgetActivity(turn.Scope, turn.DeliveryID)
	if err != nil || root.RootMessageID == trigger {
		return trigger, err
	}
	source, err := r.Message(turn.Scope, root.RootMessageID)
	if err != nil || discussionRequest(source) == openDiscussion {
		return trigger, err
	}
	return source.ID, nil
}

func discussionRequest(trigger domain.Message) discussionStage {
	if trigger.TaskID != "" || trigger.SubareaID != "" || trigger.SourceKind != domain.SourceUser || trigger.SenderID != domain.LocalUser {
		return publicChat
	}
	asked := currentWorkClause(trigger.Content, func(clause string) bool {
		prefix := discussRequest.FindString(clause)
		return prefix != "" && !pastDiscussion.MatchString(strings.TrimSpace(clause[len(prefix):])) &&
			(len(trigger.RecipientMemberIDs) > 1 || !soloChat.MatchString(prefix))
	})
	if !asked {
		return publicChat
	}
	if currentWorkClause(trigger.Content, privateRequest.MatchString) {
		return privateDiscussion
	}
	if separateOpinions.MatchString(maskQuotedText(trigger.Content)) {
		return publicChat
	}
	return openDiscussion
}

func discussionFor(w domain.Wakeup, trigger domain.Message) discussionStage {
	if w.TaskID != "" || trigger.TaskID != "" || trigger.SubareaID != "" {
		return publicChat
	}
	if w.Reason == discussionReply && trigger.Background && trigger.QuotedSourceKind == domain.SourceMember {
		return summarizeDiscussion
	}
	if isDiscussionWake(w.Reason) && trigger.SourceKind == domain.SourceMember {
		if !trigger.Background {
			return openDiscussion
		}
		if trigger.QuotedSourceKind == domain.SourceMember {
			return summarizeDiscussion
		}
		return reviewOpinion
	}
	if w.Reason == "message" || isDiscussionWake(w.Reason) {
		return discussionRequest(trigger)
	}
	return publicChat
}

func (s *Service) relayOpinion(tx domain.Transaction, events *[]domain.Event, turn domain.Turn, trigger domain.Message, content string, recipients []domain.ID) (domain.MessageResult, error) {
	var out domain.MessageResult
	if trigger.Background {
		if len(recipients) != 1 || recipients[0] != trigger.SenderID {
			return out, domain.Problem{Code: domain.Invalid, Message: "请把私下意见回复给发起人"}
		}
	} else if len(trigger.RecipientMemberIDs) > 1 {
		if len(recipients) != len(trigger.RecipientMemberIDs)-1 || !slices.Contains(trigger.RecipientMemberIDs, turn.MemberID) {
			return out, domain.Invalid
		}
		for _, id := range recipients {
			if !slices.Contains(trigger.RecipientMemberIDs, id) {
				return out, domain.Forbidden
			}
		}
	}
	if len(recipients) == 0 || !validMessageInput(domain.MessageInput{Content: content, RecipientMemberIDs: recipients}) || !validRecipientIDs(recipients) {
		return out, domain.Invalid
	}
	m := quotedMessage(turn.Scope, turn.MemberID, domain.SourceMember, content, trigger)
	m.Background, m.RecipientMemberIDs = true, recipients
	var err error
	out.Message, err = tx.InsertMessage(m)
	if err != nil {
		return out, err
	}
	if err := s.routeDiscussionTurn(tx, events, turn, &out, recipients); err != nil {
		return out, err
	}
	if err := recordPrivateInvitations(tx, events, trigger, out.DeliveryOutcomes); err != nil {
		return out, err
	}
	emit(events, domain.EventTurn, turn.Scope, turn.ID)
	payload := map[string]domain.ID{"message_id": m.ID}
	if len(out.Deliveries) > 0 {
		payload["delivery_id"] = out.Deliveries[0].ID
	}
	return out, tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: turn.Scope, ActorID: turn.MemberID,
		Type: "discussion_relayed", EntityType: "turn", EntityID: turn.ID, CreatedAt: m.CreatedAt,
		Payload: auditPayload(payload)})
}

func recordPrivateInvitations(tx domain.Transaction, events *[]domain.Event, source domain.Message, invitations []domain.RecipientDeliveryOutcome) error {
	if source.SourceKind != domain.SourceUser || source.Route == nil {
		return nil
	}
	outcomes := slices.Clone(source.Route.DeliveryOutcomes)
	changed := false
	for i, pending := range outcomes {
		if pending.Status != domain.DeliveryOutcomeCollecting {
			continue
		}
		for _, invitation := range invitations {
			if invitation.RecipientMemberID == pending.RecipientMemberID {
				outcomes[i] = invitation
				changed = true
				break
			}
		}
	}
	if !changed {
		return nil
	}
	route := domain.MessageRouteReceipt{
		Status: source.Route.Status, RecipientMemberIDs: source.Route.RecipientMemberIDs, DeliveryOutcomes: outcomes,
	}
	if err := insertMessageRouteEvent(tx, source, messageRouteReceipt, messageRouteFacts{Route: route}); err != nil {
		return err
	}
	emitMessage(events, source)
	return nil
}

func (s *Service) finishPrivateOpinion(tx domain.Transaction, events *[]domain.Event, turn domain.Turn, stage discussionStage) error {
	trigger, err := turnTrigger(tx, turn)
	if err != nil {
		return err
	}
	var recipients []domain.ID
	if stage == reviewOpinion {
		recipients = []domain.ID{trigger.SenderID}
	} else if len(trigger.RecipientMemberIDs) > 1 {
		recipients = slices.DeleteFunc(slices.Clone(trigger.RecipientMemberIDs), func(id domain.ID) bool { return id == turn.MemberID })
	} else {
		return nil
	}
	content := turn.Receipt.Text
	turn.Receipt.Text = ""
	if turn.CancelRequestedAt != nil || turn.AcceptedAt == nil {
		return nil
	}
	_, err = s.relayOpinion(tx, events, turn, trigger, content, recipients)
	return err
}
