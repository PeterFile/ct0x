package platform

import (
	"regexp"
	"slices"
	"strings"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

var reviewRequest = regexp.MustCompile(`(?i:\breview\b)|评审|点评|提意见`)
var followupChange = regexp.MustCompile(`^(?:@\S+\s+)*(?:请|帮我|麻烦|现在|这次|本次|再|继续|接着|重新|还要|需要|\s)*(?:修改|修复|修一下|继续修|调整|变更|补充|增加|添加|新增|加上|加一|加个|改|移除|删除|替换|优化|完善|保留|[^，。]{1,40}(?:改为|改成|换成|替换为)|(?:把|将|给).{1,70}(?:改|换|加|移除|删除|替换|调))`)

var followupQuestion = regexp.MustCompile(`[?？]|什么|哪些|怎么|如何|是否|能不能|修到哪|做到了哪|[吗呢][。！!\s]*$`)
var referenceOnly = regexp.MustCompile(`(?:^|[，,。；;\s])仅?供参考[。!！\s]*$`)
var followupContext = regexp.MustCompile(`^(?:@\S+\s+)*(?:改动|修改[前后]|修改过|已经|曾经|刚才|此前|原来|不要|别|暂不|不用|谢谢|仅?供参考)`)

func discussionFollowup(source domain.Message) bool {
	text := directoryQuotes.ReplaceAllString(source.Content, " ")
	return isProgressOnly(text) || reviewRequest.MatchString(text) || referenceOnly.MatchString(text) ||
		(source.SubareaID != "" || source.TaskID != "") && followupQuestion.MatchString(text)
}

func asksForChange(body string) bool {
	return currentWorkClause(body, func(clause string) bool {
		return !followupContext.MatchString(clause) && followupChange.MatchString(clause)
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
		return finishMessageRoute(tx, events, intent, source, nil, domain.MessageRouteUnavailable, reason, nil)
	}
	proposal := &routeproposal.Proposal{Intent: routeproposal.Discuss, TaskID: task.ID, Workspace: routeproposal.Workspace{Need: routeproposal.NoWorkspaceNeed, Target: routeproposal.NoTarget, Limit: routeproposal.Unchanged}}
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
	notify := action == "continue" && !explicitOwner && (strings.Contains(body, "知会") || strings.Contains(body, "通知一下"))
	discussion := setup.workBlocked || !explicitOwner && !handoff && !notify || task.Status == domain.TaskCancelled ||
		(action == "" && !asksForChange(body))
	if discussion {
		if setup.workBlocked || !explicitOwner {
			proposal.Intent = routeproposal.DiscussOnly
		}
		return completeRoutedChat(tx, events, intent, source, proposal, domain.MessageRouteResolved, "", members)
	}
	var nextOwner domain.ID
	if action != "supplement" || task.Status == domain.TaskCompleted {
		action = "continue"
	}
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
