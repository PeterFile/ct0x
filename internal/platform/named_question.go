package platform

import (
	"regexp"
	"strings"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

const addressedName = `([^@，,。：:、？！；;!?\n]{1,100}?)\s*[,，:：]?\s*`

var directQuestion = regexp.MustCompile(`^(?:请问\s*)?` + addressedName + `你(?:觉得|认为|怎么看|怎么想|如何看|有什么|有何|推荐|会选|选哪个|呢|知道|了解|建议|的看法|对.{1,80}(?:怎么看|有什么|有何))`)
var requestedAnswer = regexp.MustCompile(`^(?:请让|让|请|麻烦)\s*` + addressedName + `(?:本人|自己)?来?(?:回答|答一下|介绍一下|说说|谈谈|聊聊|给个建议|怎么看)`)
var jointDiscussion = regexp.MustCompile(`你们|(?:一起|互相|相互|共同|自己|两个|两位|大家)(?:来)?(?:讨论|商量|聊聊|交流)|[？?，,。；;\n]\s*[^，,。？?\n]{1,20}(?:你(?:觉得|认为|怎么看|呢)|再补充|也(?:来|说说|回答)|接着说)`)

func bindNamedQuestion(r domain.Reader, intent *domain.DispatchIntent) error {
	text := strings.TrimSpace(intent.Input.Content)
	match := directQuestion.FindStringSubmatch(text)
	if match == nil {
		match = requestedAnswer.FindStringSubmatch(text)
	}
	if match == nil || jointDiscussion.MatchString(text[len(match[0]):]) {
		return nil
	}
	name := strings.TrimSpace(match[1])
	for q := (domain.PageQuery{Limit: 100}); ; {
		page, err := r.Members(intent.Scope, q)
		if err != nil {
			return err
		}
		for _, member := range page.Items {
			if member.TaskID != "" || !strings.EqualFold(strings.TrimSpace(member.Name), name) {
				continue
			}
			if intent.MemberID != "" {
				intent.MemberID = ""
				return nil
			}
			intent.RouteKind, intent.MemberID = "explicit", member.ID
		}
		if page.NextCursor == "" {
			return nil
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
		return finishMessageRoute(tx, events, intent, source, nil, domain.MessageRouteUnavailable, "指定成员当前不可用，请重新安排", nil)
	}
	p := discussionPolicy(setup.policy)
	sent := domain.MessageResult{Message: source}
	event := discussionEvent(source, p, source.ID, "", 1)
	event.TriggerMessageID = source.ID
	if err := startDiscussion(tx, events, &sent, p, recipients, event, intent.MemberID); err != nil {
		return err
	}
	proposal := &routeproposal.Proposal{Intent: routeproposal.DiscussOnly}
	return finishMessageRoute(tx, events, intent, source, proposal, domain.MessageRouteResolved, "", sent.Deliveries)
}
