package platform

import (
	"regexp"
	"strings"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

const memberNamePrefix = `([^@，,。：:、？！；;!?\n]{1,100}?)\s*`
const addressedName = memberNamePrefix + `[,，:：]?\s*`

var questionAddress = regexp.MustCompile(`^(?:请问\s*)?` + memberNamePrefix + `[,，:：]\s*`)
var secondPersonQuestion = regexp.MustCompile(`^[你您][^，,。？！；;!?\n]*(?:[？?]|[吗呢]\s*[。！!]?$|怎么|如何|什么|怎样|哪[里个些种一]|能否|是否)`)
var directQuestion = regexp.MustCompile(`^(?:请问\s*)?` + addressedName + `你(?:觉得|认为|怎么看|怎么想|如何看|有什么|有何|推荐|会选|选哪个|呢|知道|了解|建议|的看法|对.{1,80}(?:怎么看|有什么|有何))`)
var requestedAnswer = regexp.MustCompile(`^(?:请让|让|请|麻烦)\s*` + addressedName + `(?:本人|自己)?来?(?:回答|答一下|介绍一下|说说|谈谈|聊聊|给个建议|怎么看)`)
var jointDiscussion = regexp.MustCompile(`你们|(?:和|跟|与).{0,24}(?:讨论|商量|交流|探讨|聊聊)|(?:一起|互相|相互|共同|自己|两个|两位|大家)(?:来)?(?:讨论|商量|聊聊|交流|探讨)|[？?，,。；;\n]\s*[^，,。？?\n]{1,20}(?:[，,：:]\s*[你您]|你(?:觉得|认为|怎么看|呢)|再补充|也(?:来|说说|回答)|接着说)`)

var recruitIntroduction = regexp.MustCompile(`^(?:请|麻烦)?让\s*([它他她])\s*(?:来)?(?:介绍(?:一下|下)?自己|自我介绍(?:一下|下)?|做(?:一下|个)?自我介绍)[吧。！？!?]*$`)

func bindRecruitIntroduction(r domain.Reader, intent *domain.DispatchIntent) error {
	if intent.Sequence <= 1 {
		return nil
	}
	history, err := r.History(intent.Scope, domain.HistoryQuery{
		SubareaID: new(domain.ID), ThroughSequence: intent.Sequence - 1,
		PageQuery: domain.PageQuery{Limit: 3},
	})
	if err != nil {
		return err
	}
	for i, source := range history.Items {
		if source.SourceKind != domain.SourceUser {
			continue
		}
		members, err := r.ChatRecruits(source)
		if err != nil || len(members) != 1 {
			return err
		}
		member := members[0]
		for _, msg := range history.Items[:i] {
			if !(msg.SourceKind == domain.SourceMember && msg.SenderID == member.CreatorID ||
				msg.SourceKind == domain.SourcePlatform && msg.SenderID == member.ID) {
				return nil
			}
		}
		intent.RouteKind, intent.MemberID = "explicit", member.ID
		break
	}
	return nil
}

func bindNamedQuestion(r domain.Reader, intent *domain.DispatchIntent) error {
	text := maskQuotedText(strings.TrimSpace(intent.Input.Content))
	intro := recruitIntroduction.FindStringSubmatch(text)
	match := intro
	if match == nil {
		match = directQuestion.FindStringSubmatch(text)
	}
	if match == nil {
		match = requestedAnswer.FindStringSubmatch(text)
	}
	if match == nil {
		match = questionAddress.FindStringSubmatch(text)
		if match == nil || !secondPersonQuestion.MatchString(text[len(match[0]):]) {
			return nil
		}
	}
	if jointDiscussion.MatchString(text[len(match[0]):]) {
		return nil
	}
	name := strings.TrimSpace(match[1])
	member, ambiguous, err := uniqueChannelMember(r, intent.Scope, func(m domain.Member) bool {
		return strings.EqualFold(strings.TrimSpace(m.Name), name)
	})
	if err == nil && member.ID == "" && !ambiguous && intent.Input.ReplyToMessageID == "" && intro != nil {
		return bindRecruitIntroduction(r, intent)
	}
	if member.ID != "" || ambiguous {
		intent.RouteKind, intent.MemberID = "explicit", member.ID
	}
	return err
}

func uniqueChannelMember(r domain.Reader, scope domain.Scope, match func(domain.Member) bool) (domain.Member, bool, error) {
	var found domain.Member
	for q := (domain.PageQuery{Limit: 100}); ; {
		page, err := r.Members(scope, q)
		if err != nil {
			return domain.Member{}, false, err
		}
		for _, member := range page.Items {
			if member.TaskID != "" || !match(member) {
				continue
			}
			if found.ID != "" {
				return domain.Member{}, true, nil
			}
			found = member
		}
		if page.NextCursor == "" {
			return found, false, nil
		}
		q.Before = page.NextCursor
	}
}

func (s *Service) routeNamedQuestion(tx domain.Transaction, events *[]domain.Event, intent domain.DispatchIntent, source domain.Message, setup chatRouteSetup) error {
	if intent.MemberID == "" {
		return finishMessageRoute(tx, events, intent, source, nil, domain.MessageRouteUnavailable, "频道有同名成员，请用 @ 选择要回答的成员", nil)
	}
	recipients, unavailable, err := s.chatRecipients(tx, setup, []domain.ID{intent.MemberID})
	if err != nil {
		return err
	}
	if unavailable {
		outcomes := recipientOutcomes([]domain.ID{intent.MemberID}, domain.DeliveryOutcomeRecipientUnavailable, "指定成员当前不可用，请重新安排")
		return finishMessageRoute(tx, events, intent, source, nil, domain.MessageRouteUnavailable, "指定成员当前不可用，请重新安排", nil, outcomes...)
	}
	sent, err := deliverNamedQuestion(tx, events, setup.policy, source, recipients[0])
	if err != nil {
		return err
	}
	proposal := &routeproposal.Proposal{Intent: routeproposal.DiscussOnly}
	status := domain.MessageRouteResolved
	detail := sent.DeliveryNotice
	if len(sent.Deliveries) == 0 {
		status = domain.MessageRouteUnavailable
		if detail == "" {
			detail = "未能向指定成员投递该问题"
		}
	}
	return finishMessageRoute(tx, events, intent, source, proposal, status, detail, sent.Deliveries, sent.DeliveryOutcomes...)
}

func deliverNamedQuestion(tx domain.Transaction, events *[]domain.Event, p domain.Policy, source domain.Message, target domain.ID) (domain.MessageResult, error) {
	sent := domain.MessageResult{Message: source}
	p = discussionPolicy(p)
	event := discussionEvent(source, p, source.ID, "", 1)
	event.TriggerMessageID = source.ID
	err := startDiscussion(tx, events, &sent, p, []domain.ID{target}, event, target)
	return sent, err
}

func (s *Service) forwardQuestion(tx domain.Transaction, events *[]domain.Event, a access, in domain.ToolSendMessageInput) (domain.MessageResult, error) {
	var out domain.MessageResult
	if in.AsReply || in.Content != "" || len(in.RecipientMemberIDs) != 1 {
		return out, domain.Problem{Code: domain.Invalid, Message: "转交原问题时请留空正文，只选一位成员，不同时发布答复"}
	}
	target := in.RecipientMemberIDs[0]
	if a.wakeup.Reason != "message" || a.turn.TaskID != "" || target == a.member.ID || target == "" ||
		!teamCoordinator(a.policy, a.member.ID) || !memberAllowsTool(a.member, domain.ToolListMembers) {
		return out, domain.Forbidden
	}
	more, err := tx.TurnHasAdditionalInput(a.turn.ID)
	if err != nil {
		return out, err
	}
	if more {
		return out, domain.PreconditionFailed
	}
	activity, err := tx.AgentRunActivity(a.turn.ID, domain.PageQuery{Limit: 1})
	if err != nil {
		return out, err
	}
	if len(activity.Messages) != 0 {
		return out, domain.PreconditionFailed
	}
	delivery, err := tx.Delivery(a.turn.Scope, a.turn.DeliveryID)
	if err != nil {
		return out, err
	}
	source, err := tx.Message(a.turn.Scope, delivery.MessageID)
	if err != nil {
		return out, err
	}
	if !localRouteTextInScope(a.turn.Scope, source) || source.TaskID != "" || source.SubareaID != "" || len(source.RecipientMemberIDs) != 0 ||
		(in.ReplyToMessageID != "" && in.ReplyToMessageID != source.ID) || jointDiscussion.MatchString(source.Content) {
		return out, domain.Forbidden
	}
	intent, err := tx.LatestMessageDispatch(source.Scope, source.ID)
	if err != nil {
		return out, err
	}
	if intent.RouteKind != "channel_default" || intent.DeliveryID != delivery.ID || intent.MemberID != a.member.ID {
		return out, domain.Forbidden
	}
	setup, err := s.channelSetup(tx, source.Scope)
	if err != nil {
		return out, err
	}
	if setup.channel.DefaultChatMemberID != a.member.ID {
		return out, domain.Forbidden
	}
	text := strings.ToLower(maskQuotedText(source.Content))
	named, ambiguous, err := uniqueChannelMember(tx, source.Scope, func(m domain.Member) bool {
		return m.ID != a.member.ID && strings.Contains(text, strings.ToLower(strings.TrimSpace(m.Name)))
	})
	if err != nil {
		return out, err
	}
	if ambiguous {
		return out, domain.Problem{Code: domain.Forbidden, Message: "无法确定收件人，请用 @ 选择成员"}
	}
	if named.ID != target || named.CreatedAt.After(source.CreatedAt) || !s.eligibleChatMember(setup.node, setup.policy, named) {
		return out, domain.Problem{Code: domain.Forbidden, Message: "无法转交给这位成员，请检查点名和成员状态"}
	}
	out, err = deliverNamedQuestion(tx, events, setup.policy, source, target)
	if err != nil {
		return out, err
	}
	if len(out.Deliveries) != 1 {
		msg := "未能转交原问题，已达到本轮讨论限额"
		if out.DeliveryNotice != "" {
			msg = out.DeliveryNotice
		}
		return out, domain.Problem{Code: domain.PreconditionFailed, Message: msg}
	}
	emitMessage(events, source)
	emit(events, domain.EventTurn, a.turn.Scope, a.turn.ID)
	return out, tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: a.turn.Scope, ActorID: a.member.ID, Type: "question_forwarded",
		EntityType: "turn", EntityID: a.turn.ID, CreatedAt: now(), Payload: auditPayload(map[string]domain.ID{
			"message_id": source.ID, "recipient_member_id": target, "delivery_id": out.Deliveries[0].ID,
		})})
}
