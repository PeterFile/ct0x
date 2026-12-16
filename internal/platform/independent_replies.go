package platform

import (
	"regexp"
	"strings"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

const independentReply = "independent_reply"

var pairDirective = regexp.MustCompile(followupPrefix + `(?:你们(?:[两2][个人位]|俩)|你俩|两位)\s*[,，]?\s*(?:分别|各自|每人|一人|各)\s*` +
	`(?:在[^，,。？！!?；;\n]{1,80}?)?(?:写|新建|创建|提交|给|列|提|做|说|谈|发表|回答|回复|整理|分析|总结|评估|检查|完成|输出)`)

var pairException = regexp.MustCompile(`不|禁止|暂停|先别|讨论|商量|待办|如果|假如|互相|一起|共同`)

func independentPairRequest(m domain.Message) bool {
	if m.TaskID != "" || m.SubareaID != "" || m.ReplyToMessageID != "" {
		return false
	}
	directive := pairDirective.FindString(m.Content)
	return directive != "" && !pairException.MatchString(directive) && !strings.ContainsAny(m.Content, "？?") &&
		messageWorkIntent(m) == workPossible
}

func channelPair(r domain.Reader, scope domain.Scope) ([]domain.ID, error) {
	var ids []domain.ID
	for q := (domain.PageQuery{Limit: 100}); ; {
		page, err := r.Members(scope, q)
		if err != nil {
			return nil, err
		}
		for _, member := range page.Items {
			if member.TaskID == "" {
				ids = append(ids, member.ID)
				if len(ids) > 2 {
					return nil, nil
				}
			}
		}
		if page.NextCursor == "" {
			if len(ids) != 2 {
				return nil, nil
			}
			return ids, nil
		}
		q.Before = page.NextCursor
	}
}

func (s *Service) routeIndependentReplies(tx domain.Transaction, events *[]domain.Event, intent domain.DispatchIntent, source domain.Message, setup chatRouteSetup) error {
	intent.RouteKind = "explicit"
	targets := intent.Input.RecipientMemberIDs
	if len(targets) != 2 {
		return finishMessageRoute(tx, events, intent, source, nil, domain.MessageRouteUnavailable, "请用 @ 指定两位成员分别完成", nil)
	}
	members, unavailable, err := s.chatRecipients(tx, setup, targets)
	if err != nil {
		return err
	}
	if unavailable {
		return finishMessageRoute(tx, events, intent, source, nil, domain.MessageRouteUnavailable, "指定的两位成员未能全部接话，请检查成员状态或重新安排", nil)
	}
	var deliveries []domain.Delivery
	for _, member := range members {
		d, err := enqueue(tx, events, source, member, domain.Wakeup{Reason: independentReply})
		if err != nil {
			return err
		}
		deliveries = append(deliveries, d)
	}
	proposal := &routeproposal.Proposal{Intent: routeproposal.DiscussOnly}
	return finishMessageRoute(tx, events, intent, source, proposal, domain.MessageRouteResolved, "", deliveries)
}
