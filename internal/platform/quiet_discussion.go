package platform

import (
	"regexp"
	"strings"

	"agentworkspace/internal/domain"
)

type discussionStage uint8

const (
	publicChat discussionStage = iota
	openDiscussion
	directedDiscussion
	reviewOpinion
	summarizeDiscussion
)

var groupDiscussion = regexp.MustCompile(`^` + currentWorkPrefix + `(?:麻烦|让)?(?:你们(?:两个|俩|两位)?|大家|两位|一起|共同|互相|相互)[，,\s]*` +
	`(?:请|先|自己|一起|共同|互相|相互|私下|在后台|后台|再|来|\s)*(?:讨论|商量|探讨|交流)`)
var discussWithPeer = regexp.MustCompile(`^` + currentWorkPrefix + `(?:你(?:和|与|跟)[^，。？！,?!\s]{1,24}?)?(?:讨论|商量|探讨|交流)(?:一下|下|$)`)
var separateOpinions = regexp.MustCompile(`分别|各自|各说|各写|各发|公开讨论|在群里讨论|逐个发言|展示讨论过程`)
var pastDiscussion = regexp.MustCompile(`^(?:了|过|的|完了吗|记录|历史|结果|结论|内容|过程|情况|得|到哪|什么|吗|区|组|会)`)

func discussionFor(w domain.Wakeup, trigger domain.Message) discussionStage {
	if w.TaskID != "" || trigger.TaskID != "" || trigger.SubareaID != "" {
		return publicChat
	}
	if isDiscussionWake(w.Reason) && trigger.Background {
		if trigger.QuotedSourceKind == domain.SourceMember {
			return summarizeDiscussion
		}
		return reviewOpinion
	}
	if w.Reason != "message" || !localRouteTextInScope(w.Scope, trigger) || len(trigger.RecipientMemberIDs) != 0 {
		return publicChat
	}
	text := strings.TrimSpace(directoryQuotes.ReplaceAllString(trigger.Content, " "))
	if separateOpinions.MatchString(text) {
		return publicChat
	}
	if prefix := groupDiscussion.FindString(text); prefix != "" && !pastDiscussion.MatchString(strings.TrimSpace(text[len(prefix):])) {
		return openDiscussion
	}
	if discussWithPeer.MatchString(text) {
		return directedDiscussion
	}
	return publicChat
}

func (s *Service) relayOpinion(tx domain.Transaction, events *[]domain.Event, turn domain.Turn, trigger domain.Message, content string, recipients []domain.ID) (domain.MessageResult, error) {
	var out domain.MessageResult
	if len(recipients) != 1 || trigger.Background && recipients[0] != trigger.SenderID {
		return out, domain.Problem{Code: domain.Invalid, Message: "请只向一位讨论队友发送观点，收到观点后只回复发起人"}
	}
	if !validMessageInput(domain.MessageInput{Content: content}) || !validRecipientIDs(recipients) {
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
	if len(out.Deliveries) == 0 {
		return out, nil
	}
	emit(events, domain.EventTurn, turn.Scope, turn.ID)
	return out, tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: turn.Scope, ActorID: turn.MemberID,
		Type: "discussion_relayed", EntityType: "turn", EntityID: turn.ID, CreatedAt: m.CreatedAt,
		Payload: auditPayload(map[string]domain.ID{"message_id": m.ID, "delivery_id": out.Deliveries[0].ID})})
}

func (s *Service) inviteOnlyPeer(tx domain.Transaction, events *[]domain.Event, turn domain.Turn, content string) (bool, error) {
	more, err := tx.TurnHasAdditionalInput(turn.ID)
	if err != nil || more {
		return false, err
	}
	trigger, err := turnTrigger(tx, turn)
	if err != nil || trigger.WorkHold || trigger.ReplyToMessageID != "" {
		return false, err
	}
	peer, ambiguous, err := uniqueChannelMember(tx, turn.Scope, func(m domain.Member) bool {
		return m.ID != turn.MemberID && !m.CreatedAt.After(trigger.CreatedAt)
	})
	if err != nil || ambiguous || peer.ID == "" {
		return false, err
	}
	setup, err := s.channelSetup(tx, turn.Scope)
	if err != nil || !s.eligibleChatMember(setup.node, setup.policy, peer) {
		return false, err
	}
	author, err := tx.Member(turn.Scope, turn.MemberID)
	if err != nil || !discussionMember(setup.policy, author) || !memberAllowsTool(author, domain.ToolSendMessage) {
		return false, err
	}
	out, err := s.relayOpinion(tx, events, turn, trigger, content, []domain.ID{peer.ID})
	return len(out.Deliveries) > 0, err
}
