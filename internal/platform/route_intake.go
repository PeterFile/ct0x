package platform

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

const (
	messageRouteOperation    = "send_message"
	messageRouteReceipt      = "chat_route_receipt"
	noChatRecipient          = "暂无成员可接话，请先添加成员或检查 Agent，再重新安排"
	messageRouteSaveDeadline = 5 * time.Second
	routeWorkers             = 16
)

type MessageRouter interface {
	ProposeMessageRoute(context.Context, routeproposal.Request) (routeproposal.Proposal, error)
}

type messageRouteEvaluation struct {
	Proposal *routeproposal.Proposal
	Failure  string
}

type messageRouteFacts struct {
	Recovered bool                       `json:"recovered,omitempty"`
	Proposal  *routeproposal.Proposal    `json:"proposal,omitempty"`
	Route     domain.MessageRouteReceipt `json:"route"`
}

type chatRouteSetup struct {
	project     domain.Project
	channel     domain.Channel
	node        *executionNode
	policy      domain.Policy
	quote       domain.Message
	workBlocked bool
}

func (r chatRouteSetup) channelScope() domain.Scope {
	return domain.Scope{ProjectID: r.channel.ProjectID, ChannelID: r.channel.ID}
}

func (s *Service) channelSetup(r domain.Reader, scope domain.Scope) (setup chatRouteSetup, err error) {
	setup.channel, err = r.Channel(scope)
	if err != nil {
		return setup, err
	}
	setup.project, err = r.Project(scope.ProjectID)
	if err != nil {
		return setup, err
	}
	if setup.channel.ArchivedAt != nil || setup.project.ArchivedAt != nil {
		return setup, domain.Conflict
	}
	setup.node, err = s.executionNode(setup.project.NodeID)
	if err != nil {
		return setup, err
	}
	setup.policy, err = policy(r, scope)
	return setup, err
}

func (s *Service) chatRouteSetup(r domain.Reader, m domain.Message) (setup chatRouteSetup, err error) {
	setup, err = s.channelSetup(r, m.Scope)
	if err != nil {
		return setup, err
	}
	setup.quote, err = loadRouteQuote(r, m.Scope, m.ReplyToMessageID)
	if err != nil {
		return setup, err
	}
	setup.workBlocked, err = chatWorkBlocked(r, m)
	return setup, err
}

func (s *Service) signalMessageRoutes() {
	select {
	case s.routeWake <- struct{}{}:
	default:
	}
}

func (s *Service) recoverMessageRoutes(ctx context.Context) error {
	type completion struct {
		scope   domain.Scope
		retryAt time.Time
	}
	completed := make(chan completion, routeWorkers)
	active := make(map[domain.Scope]bool, routeWorkers)
	delays := make(map[domain.Scope]time.Time)
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	var workers sync.WaitGroup
	defer workers.Wait()
	for {
		at := now()
		for scope, retryAt := range delays {
			if !at.Before(retryAt) {
				delete(delays, scope)
			}
		}
		items, err := view(ctx, s, func(r domain.Reader) ([]domain.DispatchIntent, error) {
			return r.PendingChannelRoutes(routeWorkers + len(active) + len(delays))
		})
		if err != nil && ctx.Err() == nil {
			slog.Warn("读取待安排的频道消息失败", "error", err)
		}
		for _, item := range items {
			if len(active) == routeWorkers {
				break
			}
			if active[item.Scope] || !delays[item.Scope].IsZero() {
				continue
			}
			active[item.Scope] = true
			workers.Go(func() {
				result := completion{scope: item.Scope}
				if err := s.routeUserMessage(ctx, item); err != nil && ctx.Err() == nil {
					slog.Warn("频道消息安排失败", "message_id", item.MessageID, "error", err)
					result.retryAt = now().Add(time.Second)
				}
				completed <- result
			})
		}
		select {
		case <-ctx.Done():
			return nil
		case result := <-completed:
			delete(active, result.scope)
			if !result.retryAt.IsZero() {
				delays[result.scope] = result.retryAt
			}
		case <-tick.C:
		case <-s.routeWake:
		}
	}
}

func (s *Service) routeUserMessage(ctx context.Context, intent domain.DispatchIntent) error {
	release := s.guardFiles("channel-route:" + string(scopeID(intent.Scope)))
	defer release()
	var snapshot routeSnapshot
	var request routeproposal.Request
	var eval messageRouteEvaluation
	var ask, finish bool
	err := s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		latest, err := tx.LatestMessageDispatch(intent.Scope, intent.MessageID)
		if err != nil {
			return err
		}
		if latest.SourceID != intent.SourceID || latest.State != "pending" {
			return nil
		}
		intent = latest
		source, err := tx.Message(intent.Scope, intent.MessageID)
		if err != nil {
			return err
		}
		setup, err := s.chatRouteSetup(tx, source)
		if staleMessageRoute(err) {
			return finishMessageRoute(tx, events, intent, source, nil, domain.MessageRouteUnavailable, "频道消息目前无法安排", nil)
		}
		if err != nil {
			return err
		}
		if len(intent.Snapshot) == 0 {
			handled, err := s.routeWithoutModel(tx, events, intent, source, setup)
			if handled || err != nil {
				return err
			}
			if s.cfg.MessageRouter == nil {
				return s.commitProposedRoute(tx, events, intent, source, setup, messageRouteEvaluation{Failure: "模型路由暂不可用"})
			}
			snapshot, err = s.routeSnapshot(tx, source, setup)
			if errors.Is(err, routeproposal.ErrInputTooLarge) || errors.Is(err, routeproposal.ErrInvalidInput) {
				return s.commitProposedRoute(tx, events, intent, source, setup, messageRouteEvaluation{Failure: "消息或候选超出模型路由范围"})
			}
			if err != nil {
				return err
			}
			intent.Snapshot = auditPayload(snapshot)
		} else if err := json.Unmarshal(intent.Snapshot, &snapshot); err != nil {
			return err
		}
		if len(intent.Proposal) != 0 {
			finish = true
			return json.Unmarshal(intent.Proposal, &eval)
		}
		if !snapshot.hasTarget() {
			return finishMessageRoute(tx, events, intent, source, nil, domain.MessageRouteUnavailable, noChatRecipient, nil)
		}
		if intent.Attempts >= 2 {
			eval.Failure, finish = "模型路由多次中断，已重新核对可用成员", true
			return nil
		}
		if intent.Attempts > 0 {
			if err := snapshot.checkBotCards(tx, source.Scope); err != nil {
				return err
			}
		}
		request, err = snapshot.modelRequest(source.Content)
		if err != nil {
			return err
		}
		if s.cfg.MessageRouter == nil {
			eval.Failure, finish = "模型路由暂不可用", true
			return nil
		}
		intent.Attempts++
		ask = true
		return tx.SaveDispatch(intent)
	})
	if err != nil {
		if staleMessageRoute(err) {
			return s.failUserRoute(ctx, intent, err)
		}
		return err
	}
	if !ask && !finish {
		return nil
	}
	if ask {
		eval = s.evaluateMessageRoute(ctx, request, snapshot, intent.Input.Content)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, messageRouteSaveDeadline)
		defer cancel()
		intent.Proposal = auditPayload(eval)
		if err := s.update(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
			return tx.SaveDispatch(intent)
		}); err != nil {
			return err
		}
	}
	err = s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		source, err := tx.Message(intent.Scope, intent.MessageID)
		if err != nil {
			return err
		}
		setup, err := s.chatRouteSetup(tx, source)
		if err != nil {
			return err
		}
		if eval.Proposal != nil {
			current, err := s.routeSnapshot(tx, source, setup)
			if staleMessageRoute(err) || errors.Is(err, routeproposal.ErrInputTooLarge) ||
				errors.Is(err, routeproposal.ErrInvalidInput) || err == nil && routeIdentity(current) != routeIdentity(snapshot) {
				eval = messageRouteEvaluation{Failure: "消息的成员、任务或授权已变化，已重新核对可用成员"}
			} else if err != nil {
				return err
			}
		}
		if eval.Failure != "" && source.TaskID == "" && source.SubareaID == "" {
			if handled, err := s.routeWithoutModel(tx, events, intent, source, setup); handled || err != nil {
				return err
			}
		}
		return s.commitProposedRoute(tx, events, intent, source, setup, eval)
	})
	if staleMessageRoute(err) {
		return s.failUserRoute(ctx, intent, err)
	}
	return err
}

func (s *Service) evaluateMessageRoute(ctx context.Context, request routeproposal.Request, snapshot routeSnapshot, input string) messageRouteEvaluation {
	ctx, cancel := context.WithTimeout(ctx, routeproposal.ModelTimeout)
	defer cancel()
	proposal, err := s.cfg.MessageRouter.ProposeMessageRoute(ctx, request)
	if err == nil {
		err = ctx.Err()
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return messageRouteEvaluation{Failure: "模型路由超时"}
	case errors.Is(err, routeproposal.ErrUnsupported):
		return messageRouteEvaluation{Failure: routeproposal.ErrUnsupported.Error()}
	case err != nil && !errors.Is(err, routeproposal.ErrInvalidProposal):
		return messageRouteEvaluation{Failure: "模型路由暂不可用"}
	case err != nil || !snapshot.containsProposal(proposal, input):
		return messageRouteEvaluation{Failure: "模型未返回有效路由"}
	default:
		return messageRouteEvaluation{Proposal: &proposal}
	}
}

func (s *Service) failUserRoute(ctx context.Context, intent domain.DispatchIntent, cause error) error {
	detail := "消息涉及的成员、任务或授权已变化，请重新安排"
	var problem domain.Problem
	if errors.As(cause, &problem) {
		detail = problem.Message
	}
	return s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		source, err := tx.Message(intent.Scope, intent.MessageID)
		if err != nil {
			return err
		}
		return finishMessageRoute(tx, events, intent, source, nil, domain.MessageRouteUnavailable, detail, nil)
	})
}

func (s *Service) restoreChatAdministrator(tx domain.Transaction, events *[]domain.Event, setup *chatRouteSetup) error {
	previous, err := tx.InterruptedAdministrator(setup.channelScope())
	if err != nil || previous == "" {
		return err
	}
	members, _, err := s.chatRecipients(tx, *setup, []domain.ID{previous})
	if err != nil || len(members) == 0 {
		return err
	}
	setup.channel.DefaultChatMemberID = previous
	setup.policy.CoordinatorMemberID = previous
	if err := tx.SaveChannelMetadata(setup.channel); err != nil {
		return err
	}
	emit(events, domain.EventChannel, setup.channelScope(), setup.channel.ID)
	return nil
}

func (s *Service) routeWithoutModel(tx domain.Transaction, events *[]domain.Event, intent domain.DispatchIntent, source domain.Message, setup chatRouteSetup) (bool, error) {
	if source.SubareaID != "" {
		return true, s.routeSubarea(tx, events, intent, source, setup)
	}
	targets := intent.Input.RecipientMemberIDs
	if audience := independentRequest(source); audience != noIndependentRequest && len(targets) != 1 {
		return true, s.routeIndependentReplies(tx, events, intent, source, setup, audience)
	}
	if intent.RouteKind == "explicit" && len(targets) == 0 {
		return true, s.routeNamedQuestion(tx, events, intent, source, setup)
	}
	kind := "explicit"
	explicit := len(targets) != 0
	if !explicit {
		kind = "quote"
		if setup.quote.SourceKind == domain.SourceMember && setup.quote.SubareaID == "" && setup.quote.TaskID == "" && source.TaskID == "" && source.SubareaID == "" {
			targets = []domain.ID{setup.quote.SenderID}
		}
	}
	members, unavailable, err := s.chatRecipients(tx, setup, targets)
	if err != nil {
		return false, err
	}
	var unavailableOutcomes []domain.RecipientDeliveryOutcome
	if len(targets) != 0 && unavailable {
		reason := "指定成员当前不可用，请检查成员状态和频道名单"
		if !explicit {
			reason = "引用的成员当前不可用，请重新安排"
		}
		unavailableOutcomes = unavailableRecipients(targets, members, reason)
	}
	if !explicit && len(targets) != 0 && unavailable {
		return true, finishMessageRoute(tx, events, intent, source, nil, domain.MessageRouteUnavailable, "引用的成员当前不可用，请重新安排", nil, unavailableOutcomes...)
	}
	if !explicit && len(members) == 0 && !setup.channel.BotGroup && setup.channel.DefaultChatMemberID == "" && source.TaskID == "" {
		if err := s.restoreChatAdministrator(tx, events, &setup); err != nil {
			return false, err
		}
	}
	if !explicit && len(members) == 0 && setup.channel.DefaultChatMemberID != "" {
		kind = "channel_default"
		members, _, err = s.chatRecipients(tx, setup, []domain.ID{setup.channel.DefaultChatMemberID})
		if err != nil {
			return false, err
		}
		if len(members) == 0 {
			replacement, err := s.refreshAdministrator(tx, events, source.Scope)
			if err != nil {
				return false, err
			}
			if replacement != "" {
				members = []domain.ID{replacement}
			}
		}
	}
	proposal := &routeproposal.Proposal{Intent: routeproposal.Discuss, TaskID: source.TaskID}
	var action string
	if setup.workBlocked {
		proposal.Intent = routeproposal.DiscussOnly
	} else {
		action = linkedTaskAction(source)
	}
	if action == "handoff" && len(members) != 1 {
		detail := "请选择一位可接手的频道成员"
		if explicit && len(members) == 0 {
			return true, finishMessageRoute(tx, events, intent, source, nil, domain.MessageRouteUnavailable, "指定的接手成员当前不可用", nil, unavailableOutcomes...)
		}
		return true, clarifyMessageRoute(tx, events, intent, source, setup.policy, detail, proposal)
	}
	if action != "" {
		if !explicit && action != "handoff" {
			members = nil
		}
		var nextOwner domain.ID
		if action == "handoff" {
			if !explicit {
				return true, clarifyMessageRoute(tx, events, intent, source, setup.policy, "请指名要接手的频道成员", proposal)
			}
			nextOwner = members[0]
		}
		decision, task, err := applyChatTask(tx, events, source, source.TaskID, action, nextOwner)
		if err != nil {
			return true, err
		}
		if action == "handoff" || decision != nil {
			intent.RouteKind = "task_" + action
			if action == "handoff" {
				members = nil
			}
			return true, completeRoutedChat(tx, events, intent, source, proposal, domain.MessageRouteClarification, "请查看任务安排的待决事项", members, unavailableOutcomes...)
		}
		if task != nil {
			members = slices.DeleteFunc(members, func(id domain.ID) bool { return id == task.AssigneeMemberID })
		}
		intent.RouteKind = "task_" + action
		detail := "任务已收到新的输入"
		if explicit && unavailable {
			detail = "任务已收到新的输入，部分指定成员当前不可用"
		}
		return true, completeRoutedChat(tx, events, intent, source, proposal, domain.MessageRouteResolved, detail, members, unavailableOutcomes...)
	}
	if explicit && (len(members) == 0 || unavailable && discussionRequest(source) == privateDiscussion) {
		return true, finishMessageRoute(tx, events, intent, source, nil, domain.MessageRouteUnavailable, "指定成员当前不可用，请重新安排", nil, unavailableOutcomes...)
	}
	if len(members) == 0 {
		return false, nil
	}
	var detail string
	if explicit && unavailable {
		detail = "部分指定成员当前不可用"
	}
	intent.RouteKind = kind
	return true, completeRoutedChat(tx, events, intent, source, proposal, domain.MessageRouteResolved, detail, members, unavailableOutcomes...)
}

const currentWorkPrefix = `(?:(?:本次|本轮|这次|这轮|现在|目前|暂时|暂且|请|先)\s*)*`
const holdPrefix = `^(?:但(?:是)?|不过)?(?:你们|你|大家)?` + currentWorkPrefix
const pauseAction = `(?:不要|别|勿|暂停|暂缓|暂不|禁止|不得|不能|不许|不准|不(?:用|必|需要)?)`
const workStart = `(?:执行|动手|开工|开始(?:做|修|执行)|派工)`
const approval = `(?:确认|批准|同意|审核通过)(?:方案|计划)?`
const afterApproval = `(?:(?:等待?|待)我?|` + holdPrefix + `我)` + approval + `(?:[之以]?后)?再`
const fileWrite = `(?:写入?|保存|落盘|写盘|改动?|修改|编辑|新建|创建|生成)`
const fileTarget = `(?:任何|所有|任意)?(?:(?:当前|本)?(?:项目|仓库)的?)?(?:文件|代码|源码|文档|脚本|配置文件)`

var leadingMentions = regexp.MustCompile(`^(?:@\S+(?:\s+|$))+`)
var workBackgroundClause = regexp.MustCompile(`^(?:如果|若|假如|假设|旧例|上次)|(?:上次|当时|刚才|之前)说`)
var workPauseDirective = regexp.MustCompile(holdPrefix + `(?:` + pauseAction +
	`(?:继续(?:修|改|做|处理|推进)|` + workStart + `(?:[吧呀]|一下|(?:本次|这次|这项|该)?(?:任务|工作|修复))?$)` +
	`|(?:暂停|暂缓)(?:一下|(?:当前|这项)?(?:任务|工作))?$|(?:等待?|待)我` + approval + `$)`)
var filePauseDirective = regexp.MustCompile(holdPrefix + `(?:` + pauseAction + `(?:直接|实际|自动|立即|再|去)?|(?:稍后|晚点|以后)再)` +
	`(?:` + fileWrite + `(?:` + fileTarget + `)?|动` + fileTarget + `|对` + fileTarget + `(?:进行|做)?(?:修改|改动|写入))[吧呀]?$`)
var deferredWorkDirective = regexp.MustCompile(afterApproval + `(?:` + workStart + `|(?:开始)?(?:做|实施|开发))`)
var deferredFileDirective = regexp.MustCompile(afterApproval + `(?:` + fileWrite + `|动` + fileTarget + `)`)
var negatedApproval = regexp.MustCompile(`(?:无[需须]|不(?:用|必|需|需要|要)?|别|勿)(?:再|先)?$`)
var chatDisplayDirective = regexp.MustCompile(holdPrefix + `[只仅](?:需|要)?(?:在(?:主?频道|群聊?|聊天|这里)[里中]?` +
	`(?:展示|显示|回复|贴|给|发|提供|输出)|(?:把|将)?草稿(?:发|贴|给))`)
var discussionOnlyDirective = regexp.MustCompile(`^` + currentWorkPrefix + `(?:我们|咱们|大家)?` +
	`(?:[只仅](?:做?讨论|记(?:录)?待办|引用背景)|先(?:一起)?讨论|讨论一下)`)
var planStartDirective = regexp.MustCompile(`^(?:我(?:已)?确认(?:方案|计划)[，,。]\s*)?(?:请|现在|立即|请立即)?(?:开工|开始做|开始执行|开始实施|开始开发|按(?:这个|原|刚才的)?(?:方案|计划)(?:开工|执行|实施|做))吧?[。!！]?$`)

type chatWorkIntent uint8

const (
	workPossible chatWorkIntent = iota
	workBackground
	workHeld
)

func messageWorkIntent(source domain.Message) chatWorkIntent {
	if source.SourceKind != domain.SourceUser || source.SenderID != domain.LocalUser {
		return workPossible
	}
	if source.WorkHold || executionPermissionQuestion(source.Content) {
		return workHeld
	}
	intent := workBackground
	held := currentWorkClause(source.Content, func(clause string) bool {
		intent = workPossible
		return discussionOnlyDirective.MatchString(clause) || workHoldClause(clause) ||
			strings.HasPrefix(clause, "discussion only") || strings.HasPrefix(clause, "let's discuss first") ||
			strings.HasPrefix(clause, "just discuss") || strings.HasPrefix(clause, "let's only discuss")
	})
	if held {
		return workHeld
	}
	return intent
}

func executionPermissionQuestion(text string) bool {
	text = strings.TrimSpace(maskQuotedText(text))
	end := strings.IndexAny(text, "？?")
	if end == -1 || strings.ContainsAny(text[:end], "。；;！\n") {
		return false
	}
	question := strings.TrimSpace(text[:end])
	return strings.HasSuffix(question, "可以吗") || strings.HasPrefix(question, "要先等确认再") ||
		strings.HasPrefix(question, "是否需要先确认再")
}

func explicitWorkHold(text string) bool {
	return currentWorkClause(text, workHoldClause)
}

func workHoldClause(clause string) bool {
	return workPauseDirective.MatchString(clause) || deferredByApproval(clause, deferredWorkDirective) || fileHoldClause(clause) ||
		clause == "do not start yet" || clause == "don't start yet" ||
		clause == "do not execute yet" || clause == "don't execute yet" || clause == "hold off for now"
}

func fileHoldClause(clause string) bool {
	return filePauseDirective.MatchString(clause) || chatDisplayDirective.MatchString(clause) || deferredByApproval(clause, deferredFileDirective)
}

func deferredByApproval(clause string, directive *regexp.Regexp) bool {
	at := directive.FindStringIndex(clause)
	return at != nil && !negatedApproval.MatchString(clause[:at[0]])
}

func currentWorkClause(text string, match func(string) bool) bool {
	text = strings.ToLower(maskQuotedText(text))
	for _, sentence := range strings.FieldsFunc(text, func(r rune) bool {
		return strings.ContainsRune("。；！!？?;\n", r)
	}) {
		suppressed := false
		clauses := strings.FieldsFunc(sentence, func(r rune) bool { return r == '，' || r == ',' })
		for i, clause := range clauses {
			clause = strings.TrimSpace(strings.Trim(strings.TrimSpace(clause), "（()）"))
			if strings.HasPrefix(clause, "@") {
				clause = leadingMentions.ReplaceAllString(clause, "")
			}
			if clause == "" {
				continue
			}
			if workBackgroundClause.MatchString(clause) {
				suppressed = true
			}
			if strings.HasPrefix(clause, "本轮") || strings.HasPrefix(clause, "这次") || strings.HasPrefix(clause, "现在") {
				suppressed = false
			}
			if suppressed || strings.HasSuffix(clause, "吗") || strings.Contains(clause, "是上次的要求") ||
				(i+1 < len(clauses) && strings.HasPrefix(strings.TrimSpace(clauses[i+1]), "是上次的要求")) {
				continue
			}
			if match(clause) {
				return true
			}
		}
	}
	return false
}

func chatWorkBlocked(r domain.Reader, source domain.Message) (bool, error) {
	if messageWorkIntent(source) != workPossible || discussionFollowup(source) || discussionRequest(source) != publicChat {
		return true, nil
	}
	if source.ReplyToMessageID == "" || explicitlyContinuesHeldWork(source) {
		return false, nil
	}
	return referencesChatOnlyMessage(r, source)
}

func explicitlyContinuesHeldWork(source domain.Message) bool {
	if linkedTaskAction(source) != "" {
		return true
	}
	directive := firstWorkDirective(source.Content)
	if isProgressOnly(source.Content) || strings.ContainsAny(source.Content, "？?") || strings.HasSuffix(directive, "吗") {
		return false
	}
	if planStartDirective.MatchString(strings.TrimSpace(source.Content)) {
		return true
	}
	for _, prefix := range []string{"请开始执行", "现在开始执行", "请立即执行", "请开始修", "现在开始修",
		"按刚才讨论的开始执行", "按刚才讨论的开始修", "按刚才讨论的开始做"} {
		if strings.HasPrefix(directive, prefix) {
			return true
		}
	}
	return false
}

func referencesChatOnlyMessage(r domain.Reader, source domain.Message) (bool, error) {
	for depth := 0; source.ReplyToMessageID != ""; depth++ {
		if depth == 64 {
			return true, nil
		}
		quote, err := r.Message(source.Scope, source.ReplyToMessageID)
		if err != nil {
			return false, err
		}
		if quote.Sequence >= source.Sequence {
			return false, domain.PreconditionFailed
		}
		if messageWorkIntent(quote) == workHeld {
			return true, nil
		}
		if quote.SourceKind == domain.SourceUser && quote.SenderID == domain.LocalUser &&
			explicitlyContinuesHeldWork(quote) {
			return false, nil
		}
		source = quote
	}
	return false, nil
}

func constraintDirective(clause string) bool {
	return strings.HasPrefix(clause, "补充约束") || strings.HasPrefix(clause, "补充要求") || strings.HasPrefix(clause, "补要求") ||
		strings.HasPrefix(clause, "补个要求") || strings.HasPrefix(clause, "要求改为") ||
		strings.HasPrefix(clause, "约束：") || strings.HasPrefix(clause, "约束:") ||
		strings.HasPrefix(clause, "新增约束：") || strings.HasPrefix(clause, "新增约束:")
}

var handoffDirective = regexp.MustCompile(`^(?:@\S+\s+)*` + currentWorkPrefix + `(?:(?:改由|由|麻烦)?你来?|请|麻烦)(?:接手|接管)(?:$|[^过了的前后时])`)

func linkedTaskAction(source domain.Message) string {
	if source.TaskID == "" || messageWorkIntent(source) != workPossible || discussionFollowup(source) {
		return ""
	}
	var action string
	currentWorkClause(source.Content, func(clause string) bool {
		switch {
		case constraintDirective(clause):
			action = "supplement"
		case strings.Contains(clause, "不要"), strings.Contains(clause, "不用"), strings.Contains(clause, "暂不"),
			strings.Contains(clause, "如果"), strings.Contains(clause, "曾经"), strings.Contains(clause, "原来"):
			return false
		case handoffDirective.MatchString(clause):
			action = "handoff"
		case strings.Contains(clause, "继续修"), strings.Contains(clause, "继续做"), strings.Contains(clause, "继续处理"),
			strings.HasPrefix(clause, "请续办"), strings.HasPrefix(clause, "继续推进"):
			action = "continue"
		case strings.HasPrefix(clause, "必须"), strings.Contains(clause, "也要"):
			action = "supplement"
		}
		return action != ""
	})
	return action
}

func (s *Service) commitProposedRoute(tx domain.Transaction, events *[]domain.Event, intent domain.DispatchIntent, source domain.Message, setup chatRouteSetup, eval messageRouteEvaluation) error {
	proposal := eval.Proposal
	if proposal != nil && source.TaskID != "" && linkedTaskAction(source) == "" &&
		(proposal.Intent == routeproposal.NewWork || proposal.Intent == routeproposal.ContinueTask) {
		proposal = &routeproposal.Proposal{Intent: routeproposal.Discuss, TaskID: source.TaskID,
			Speakers: proposal.Speakers}
	}
	if proposal != nil && proposal.Intent == routeproposal.Clarify && !setup.workBlocked {
		return clarifyMessageRoute(tx, events, intent, source, setup.policy, proposal.Clarification, proposal)
	}
	if setup.workBlocked {
		proposal = &routeproposal.Proposal{Intent: routeproposal.DiscussOnly, TaskID: source.TaskID}
		if eval.Proposal != nil {
			proposal.Speakers = eval.Proposal.Speakers
		}
	}
	recipients, kind, notice, err := s.fallbackChatRecipient(tx, events, setup, source, proposal)
	if err != nil {
		return err
	}
	intent.RouteKind, intent.JoinNoticeID = kind, notice
	if proposal != nil && proposal.Intent == routeproposal.NewWork {
		facts := messageRouteFacts{Proposal: proposal}
		if err := insertMessageRouteEvent(tx, source, "chat_work_proposed", facts); err != nil {
			return err
		}
		decision, task, err := admitChatProposal(tx, events, source, recipients, *proposal, nil)
		if err != nil {
			return err
		}
		if decision != nil {
			return finishMessageRoute(tx, events, intent, source, proposal, domain.MessageRouteClarification, "请查看任务准备的待决事项", nil)
		}
		if task != nil {
			return finishMessageRoute(tx, events, intent, source, proposal, domain.MessageRouteResolved, "已登记任务安排", nil)
		}
	}
	if proposal != nil && proposal.Intent == routeproposal.ContinueTask {
		if source.TaskID != "" && source.TaskID != proposal.TaskID {
			return clarifyMessageRoute(tx, events, intent, source, setup.policy, "请确认需要续办哪个任务", nil)
		}
		decision, task, err := applyChatTask(tx, events, source, proposal.TaskID, "continue", "")
		if err != nil {
			return err
		}
		if decision != nil {
			return finishMessageRoute(tx, events, intent, source, proposal, domain.MessageRouteClarification, "请查看续办任务的待决事项", nil)
		}
		if task != nil {
			return finishMessageRoute(tx, events, intent, source, proposal, domain.MessageRouteResolved, "任务已收到新的输入", nil)
		}
	}
	if len(recipients) == 0 {
		detail := noChatRecipient
		if eval.Failure != "" {
			detail = eval.Failure + "，" + detail
		}
		return finishMessageRoute(tx, events, intent, source, proposal, domain.MessageRouteUnavailable, detail, nil)
	}
	return completeRoutedChat(tx, events, intent, source, proposal, domain.MessageRouteResolved, eval.Failure, recipients)
}

func clarifyMessageRoute(tx domain.Transaction, events *[]domain.Event, intent domain.DispatchIntent, source domain.Message, p domain.Policy, question string, proposal *routeproposal.Proposal) error {
	if strings.TrimSpace(question) == "" {
		question = "请确认这次消息需要讨论还是执行什么工作"
	}
	d := domain.Decision{ID: newID(), Scope: source.Scope, Kind: domain.ClarificationDecision, Relay: "origin_channel",
		Status: domain.DecisionOpen, SourceMessageID: source.ID, AuthorMemberID: domain.LocalUser, Version: 1, CreatedAt: now(),
		Question: domain.DecisionQuestion{Text: question, Facts: source.Content, Action: domain.ContinueWork, PolicyRevision: p.Revision}}
	if err := tx.SaveDecision(d); err != nil {
		return err
	}
	emit(events, domain.EventDecision, source.Scope, d.ID)
	return finishMessageRoute(tx, events, intent, source, proposal, domain.MessageRouteClarification, question, nil)
}

func completeRoutedChat(tx domain.Transaction, events *[]domain.Event, intent domain.DispatchIntent, source domain.Message, proposal *routeproposal.Proposal, status domain.MessageRouteStatus, detail string, recipients []domain.ID, priorOutcomes ...domain.RecipientDeliveryOutcome) error {
	recipients, blocked, err := dependencyRecipients(tx, source, recipients)
	if err != nil {
		return err
	}
	if len(blocked) > 0 {
		priorOutcomes = append(priorOutcomes, blocked...)
		if len(recipients) == 0 && status == domain.MessageRouteResolved && intent.RouteKind != "task_continue" && intent.RouteKind != "task_supplement" {
			status = domain.MessageRouteUnavailable
		}
	}
	if len(recipients) > 1 && discussionRequest(source) == privateDiscussion {
		priorOutcomes = append(priorOutcomes, recipientOutcomes(recipients[1:], domain.DeliveryOutcomeCollecting, "等待发起人转交私下讨论邀请")...)
		recipients = recipients[:1]
	}
	out := domain.MessageResult{Message: source}
	handled, err := beginUserDiscussion(tx, events, &out, recipients)
	if err != nil {
		return err
	}
	if !handled {
		targets, err := activeDelegates(tx, source.Scope, followupTask(source.TaskID, source.SubareaID), recipients)
		if err != nil {
			return err
		}
		for _, recipient := range recipients {
			delivery, err := enqueueFollowup(tx, events, source, recipient, "message", targets[recipient])
			if err != nil {
				return err
			}
			out.Deliveries = append(out.Deliveries, delivery)
			out.DeliveryOutcomes = append(out.DeliveryOutcomes, targets[recipient].deliveryOutcome(delivery))
		}
	}
	outcomes := append(out.DeliveryOutcomes, priorOutcomes...)
	if len(blocked) > 0 {
		out.DeliveryNotice = summarizeDeliveryNotice(outcomes)
	}
	if len(recipients) > 0 && len(out.Deliveries) == 0 && status == domain.MessageRouteResolved {
		status = domain.MessageRouteUnavailable
	}
	if detail == "" {
		detail = out.DeliveryNotice
	} else if out.DeliveryNotice != "" {
		detail += "；" + out.DeliveryNotice
	}
	return finishMessageRoute(tx, events, intent, source, proposal, status, detail, out.Deliveries, outcomes...)
}

func finishMessageRoute(tx domain.Transaction, events *[]domain.Event, intent domain.DispatchIntent, source domain.Message, proposal *routeproposal.Proposal, status domain.MessageRouteStatus, detail string, deliveries []domain.Delivery, outcomes ...domain.RecipientDeliveryOutcome) error {
	outcomes = routeDeliveryOutcomes(intent, status, detail, deliveries, outcomes)
	facts := messageRouteFacts{Proposal: proposal, Route: domain.MessageRouteReceipt{Status: status, Detail: detail, DeliveryOutcomes: outcomes}}
	for _, d := range deliveries {
		facts.Route.RecipientMemberIDs = append(facts.Route.RecipientMemberIDs, d.RecipientMemberID)
	}
	if len(deliveries) != 0 {
		intent.DeliveryID, intent.MemberID = deliveries[0].ID, deliveries[0].RecipientMemberID
	}
	intent.State, intent.Detail = string(status), detail
	if status == domain.MessageRouteResolved {
		intent.State = "routed"
	}
	at := now()
	intent.CompletedAt = &at
	if err := tx.SaveDispatch(intent); err != nil {
		return err
	}
	if err := insertMessageRouteEvent(tx, source, messageRouteReceipt, facts); err != nil {
		return err
	}
	emitMessage(events, source)
	if source.SubareaID != "" {
		return completeTaskIfReady(tx, events, source.Scope, source.SubareaID)
	}
	return completeTaskIfReady(tx, events, source.Scope, source.TaskID)
}

func insertMessageRouteEvent(tx domain.Transaction, source domain.Message, event string, facts messageRouteFacts) error {
	return tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: source.Scope, ActorID: domain.Platform, Type: event,
		EntityType: "message_route", EntityID: source.ID, CreatedAt: now(), Payload: auditPayload(facts)})
}

func messageRouteProposal(r domain.Reader, source domain.Message) (routeproposal.Proposal, bool, error) {
	events, err := r.MessageRouteEvents(source.Scope, source.ID)
	if err != nil {
		return routeproposal.Proposal{}, false, err
	}
	for i := len(events) - 1; i >= 0; i-- {
		event := events[i]
		if event.ActorID != domain.Platform || (event.Type != messageRouteReceipt && event.Type != "chat_work_proposed") {
			continue
		}
		var facts messageRouteFacts
		if err := json.Unmarshal(event.Payload, &facts); err != nil {
			return routeproposal.Proposal{}, false, err
		}
		if facts.Proposal != nil {
			return *facts.Proposal, true, nil
		}
	}
	return routeproposal.Proposal{}, false, nil
}
