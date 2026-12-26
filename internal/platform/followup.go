package platform

import (
	"regexp"
	"slices"
	"strings"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

const followupPrefix = `^(?:@\S+\s+)*(?:请|帮我|麻烦|现在|这次|本次|再|继续|接着|重新|还要|需要|\s)*`

var reviewRequest = regexp.MustCompile(`(?i:\breview\b)|评审|点评|提意见`)
var followupChange = regexp.MustCompile(followupPrefix + `(?:修改|修复|修一下|继续修|调整|变更|补充|增加|添加|新增|加上|加一|加个|改|移除|删除|替换|优化|完善|保留|(?:把|将|给).{1,70}(?:改|换|加|移除|删除|替换|调))`)
var followupReplacement = regexp.MustCompile(followupPrefix + `[^，。]{1,40}(?:改为|改成|换成|替换为)`)

var followupDiscussionCue = regexp.MustCompile(`[?？]|什么|啥|哪[些里儿个]|怎么|如何|是否|能不能|修到哪|做到了哪|(?:[吗呢]|有风险|(?:发|给)我看(?:看|一下)?)[。！!\s]*$`)
var followupPolarQuestion = regexp.MustCompile(`(\p{Han})不(\p{Han})[。！!\s]*$`)
var followupButtonLabel = regexp.MustCompile(`(?:怎么|如何)[^?？]+按钮`)
var referenceOnly = regexp.MustCompile(`(?:^|[，,。；;\s])仅?供参考[。!！\s]*$`)
var followupContext = regexp.MustCompile(`^(?:@\S+\s+)*(?:改动|修改[前后]|(?:修?改|修复|变更)(?:过|了|记录$)|已经|曾经|刚才|此前|原来|不要|别|暂不|不用|谢谢|仅?供参考)`)

func discussionFollowup(source domain.Message) bool {
	text := maskQuotedText(source.Content)
	if isProgressOnly(text) || referenceOnly.MatchString(text) {
		return true
	}
	linked := source.SubareaID != "" || source.TaskID != "" || source.ReplyToMessageID != "" || len(source.References) > 0
	if linked {
		if pair := followupPolarQuestion.FindStringSubmatch(text); pair != nil && pair[1] == pair[2] {
			return true
		}
	} else if !reviewRequest.MatchString(text) {
		return false
	}
	for _, clause := range strings.FieldsFunc(text, func(r rune) bool {
		return strings.ContainsRune("，。；！,;!\n", r)
	}) {
		clause = strings.TrimSpace(clause)
		discussion := linked && followupDiscussionCue.MatchString(clause)
		if !discussion && !reviewRequest.MatchString(clause) {
			continue
		}
		if followupContext.MatchString(clause) || !followupChange.MatchString(clause) {
			return true
		}
		if discussion && followupDiscussionCue.MatchString(followupButtonLabel.ReplaceAllString(clause, " ")) {
			return true
		}
	}
	return false
}

func asksForChange(body string) bool {
	return currentWorkClause(body, func(clause string) bool {
		return !followupContext.MatchString(clause) && (followupChange.MatchString(clause) || followupReplacement.MatchString(clause))
	})
}

func priorRequest(r domain.Reader, source domain.Message, id domain.ID) (domain.Message, error) {
	original, _, err := currentTaskTextSource(r, source, id)
	if err != nil {
		return domain.Message{}, err
	}
	if original.Sequence >= source.Sequence {
		return domain.Message{}, taskTextStale
	}
	record, err := r.Idempotency(admissionRecord(original))
	if err != nil {
		if staleMessageRoute(err) {
			return domain.Message{}, taskTextStale
		}
		return domain.Message{}, err
	}
	if record == nil || len(record.Result) == 0 {
		return domain.Message{}, taskTextStale
	}
	return original, nil
}

var noticeDirective = regexp.MustCompile(`(?:^|并|同时|顺便)(?:@\S+\s+)*(?:请|仅|只|只是|也)?(?:知会|通知)(?:一下|一声)?(?:\s+@\S+)*$`)

func (s *Service) routeSubarea(tx domain.Transaction, events *[]domain.Event, intent domain.DispatchIntent, source domain.Message, setup chatRouteSetup) error {
	task, err := tx.Task(source.Scope, source.SubareaID)
	if err != nil {
		return err
	}
	owner := task.AssigneeMemberID
	recipients := intent.Input.RecipientMemberIDs
	if len(recipients) == 0 {
		recipients = []domain.ID{owner}
	}
	members, unavailable, err := s.chatRecipients(tx, setup, recipients)
	if err != nil {
		return err
	}
	if unavailable || len(members) == 0 {
		reason := "指定成员当前不可用，原消息已保留"
		if len(recipients) == 1 && recipients[0] == owner {
			reason = ownerUnavailable.Message
		}
		outcomes := unavailableRecipients(recipients, members, reason)
		return finishMessageRoute(tx, events, intent, source, nil, domain.MessageRouteUnavailable, reason, nil, outcomes...)
	}
	proposal := &routeproposal.Proposal{Intent: routeproposal.Discuss, TaskID: task.ID}
	intent.RouteKind = "subarea_owner"
	if len(intent.Input.RecipientMemberIDs) > 0 {
		intent.RouteKind = "explicit"
	}
	explicitOwner := len(members) == 1 && members[0] == owner
	body := strings.TrimSpace(source.Content)
	directive := source
	directive.TaskID = task.ID
	action := linkedTaskAction(directive)
	handoff := !setup.workBlocked && action == "handoff"
	if handoff && (len(members) != 1 || explicitOwner) {
		return clarifyMessageRoute(tx, events, intent, source, setup.policy, "请指名一位要接手的成员", proposal)
	}
	notify := action == "continue" && !explicitOwner && currentWorkClause(body, noticeDirective.MatchString)
	discussion := setup.workBlocked || !explicitOwner && !handoff && !notify || task.Status == domain.TaskCancelled ||
		(action == "" && !asksForChange(body))
	if discussion {
		if setup.workBlocked || !explicitOwner {
			proposal.Intent = routeproposal.DiscussOnly
		}
		return completeRoutedChat(tx, events, intent, source, proposal, domain.MessageRouteResolved, "", members)
	}
	var nextOwner domain.ID
	action = "continue"
	if handoff {
		nextOwner = members[0]
		if task.Status != domain.TaskCompleted {
			action = "handoff"
		}
	}
	decision, updated, err := applyChatTask(tx, events, source, task.ID, action, nextOwner)
	if err != nil {
		return err
	}
	if decision != nil {
		intent.RouteKind = "task_handoff"
		return finishMessageRoute(tx, events, intent, source, proposal, domain.MessageRouteClarification, "请确认交接安排", nil)
	}
	if updated == nil {
		return completeRoutedChat(tx, events, intent, source, proposal, domain.MessageRouteResolved, "", members)
	}
	intent.RouteKind = "task_continue"
	proposal.Intent = routeproposal.ContinueTask
	if notify {
		guests := slices.DeleteFunc(members, func(id domain.ID) bool { return id == owner })
		return completeRoutedChat(tx, events, intent, source, proposal, domain.MessageRouteResolved, "", guests)
	}
	return finishMessageRoute(tx, events, intent, source, proposal, domain.MessageRouteResolved, "", nil)
}
