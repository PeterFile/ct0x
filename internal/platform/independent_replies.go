package platform

import (
	"regexp"
	"strings"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

const independentReply = "independent_reply"

type independentAudience uint8

const (
	noIndependentRequest independentAudience = iota
	independentPair
	independentGroup
)

const pairLocation = `在\s*(?:(?:当前|这个|本)?(?:项目|仓库|工程)?(?:的)?(?:根?目录|文件夹)|群里|频道|[a-zA-Z0-9_./-]+)(?:下|里|中)?\s*`
const pairDivision = `(?:分别|各自|每人|每个人|每位|一人|各)\s*`

var pairAddress = regexp.MustCompile(followupPrefix + `(?:你们(?:[两2][个人位]|俩)|你俩|两位)\s*[,，]?\s*`)
var groupAddress = regexp.MustCompile(followupPrefix + `(?:你们|大家|各位|所有人|所有成员)\s*[,，]?\s*`)
var explicitAddress = regexp.MustCompile(followupPrefix)
var pairDirective = regexp.MustCompile(`^(?:` + pairLocation + pairDivision + `|` + pairDivision + `(?:` + pairLocation + `)?)` +
	`(写|编写|新建|创建|修改|改|编辑|更新|调整|新增|补充|修复|实现|提交|给|列|提|做|说|谈|讲|分享|发表|回答|回复|整理|分析|总结|评估|检查|核对|完成|输出)`)
var independentHold = regexp.MustCompile(`^` + currentWorkPrefix + `(?:[仅只](?:作|供)?讨论|(?:这|那)?[仅只]?是(?:一个|个)?(?:例子|示例)|` +
	`(?:不要|别|勿|暂不)(?:写|修改|改|更新|创建|新建)|(?:等待?|待)(?:我|我来)?(?:确认|批准|同意))`)
var pastIndependentAction = regexp.MustCompile(`^(?:过|了|的是)`)

func independentBody(m domain.Message) (independentAudience, string) {
	audience := independentPair
	address := pairAddress.FindString(m.Content)
	if address == "" {
		audience = independentGroup
		address = groupAddress.FindString(m.Content)
		if address == "" {
			if len(m.RecipientMemberIDs) < 2 {
				return noIndependentRequest, ""
			}
			address = explicitAddress.FindString(m.Content)
		}
	}
	return audience, m.Content[len(address):]
}

func independentSpeech(body string) bool {
	if matched := pairDirective.FindStringSubmatch(body); matched != nil {
		switch matched[1] {
		case "说", "谈", "讲", "分享", "发表", "回答", "回复":
			return true
		}
	}
	return false
}

func independentRequest(m domain.Message) independentAudience {
	if m.TaskID != "" || m.SubareaID != "" || m.ReplyToMessageID != "" {
		return noIndependentRequest
	}
	audience, body := independentBody(m)
	if audience == noIndependentRequest || strings.ContainsAny(m.Content, "？?") {
		return noIndependentRequest
	}
	directive := pairDirective.FindString(body)
	if directive == "" || pastIndependentAction.MatchString(body[len(directive):]) {
		return noIndependentRequest
	}
	speech := independentSpeech(body)
	current, speechOnly := false, false
	held := currentWorkClause(body, func(clause string) bool {
		current = current || strings.HasPrefix(clause, strings.ToLower(directive))
		if speech && (filePauseDirective.MatchString(clause) || chatDisplayDirective.MatchString(clause)) {
			speechOnly = true
			return false
		}
		return independentHold.MatchString(clause) || workHoldClause(clause) || discussionOnlyDirective.MatchString(clause)
	})
	if !current || held || !speechOnly && messageWorkIntent(m) != workPossible {
		return noIndependentRequest
	}
	return audience
}

func independentRecipients(r domain.Reader, scope domain.Scope, audience independentAudience) ([]domain.ID, error) {
	var ids []domain.ID
	for q := (domain.PageQuery{Limit: 100}); ; {
		page, err := r.Members(scope, q)
		if err != nil {
			return nil, err
		}
		for _, member := range page.Items {
			if member.TaskID == "" {
				ids = append(ids, member.ID)
				if audience == independentPair && len(ids) > 2 || len(ids) > maxChatRecipients {
					return nil, nil
				}
			}
		}
		if page.NextCursor == "" {
			if audience == independentPair && len(ids) != 2 {
				return nil, nil
			}
			return ids, nil
		}
		q.Before = page.NextCursor
	}
}

func (s *Service) routeIndependentReplies(tx domain.Transaction, events *[]domain.Event, intent domain.DispatchIntent, source domain.Message, setup chatRouteSetup, audience independentAudience) error {
	intent.RouteKind = "explicit"
	targets := intent.Input.RecipientMemberIDs
	if audience == independentPair && len(targets) != 2 {
		return finishMessageRoute(tx, events, intent, source, nil, domain.MessageRouteUnavailable, "请用 @ 指定两位成员分别完成", nil)
	}
	if len(targets) == 0 || len(targets) > maxRootTurns(setup.policy) {
		return finishMessageRoute(tx, events, intent, source, nil, domain.MessageRouteUnavailable, "没有可用成员或人数超出本轮限额，请用 @ 指定成员", nil)
	}
	members, unavailable, err := s.chatRecipients(tx, setup, targets)
	if err != nil {
		return err
	}
	if unavailable {
		outcomes := unavailableRecipients(targets, members, "指定成员当前不可用，请检查成员状态或重新安排")
		return finishMessageRoute(tx, events, intent, source, nil, domain.MessageRouteUnavailable, "指定的成员未能全部接话，请检查成员状态或重新安排", nil, outcomes...)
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
