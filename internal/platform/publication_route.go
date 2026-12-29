package platform

import (
	"errors"
	"slices"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func (p publicationPrompt) route(tx domain.Transaction, events *[]domain.Event, sent *domain.MessageResult, target domain.Turn, in domain.MessageInput) (bool, error) {
	if !p.Requested() {
		return false, nil
	}
	source := sent.Message
	taskID := followupTask(source.TaskID, source.SubareaID)
	if source.TaskID != "" && source.SubareaID != "" && source.TaskID != source.SubareaID {
		return true, domain.Forbidden
	}
	if in.SteerTurnID != "" && taskID == "" {
		return true, domain.Problem{Code: domain.PreconditionFailed, Message: publicationNoTarget}
	}
	intent := newMessageDispatch(source, source.RecipientMemberIDs)
	intent.RouteKind = "explicit"
	finish := func(status domain.MessageRouteStatus, detail string) (bool, error) {
		if err := finishMessageRoute(tx, events, intent, source, nil, status, detail, nil); err != nil {
			return true, err
		}
		var err error
		sent.Message, err = tx.Message(source.Scope, source.ID)
		return true, err
	}
	decline := func(reason string) (bool, error) {
		if err := publicationNotice(tx, events, source.Scope, taskID, reason); err != nil {
			return true, err
		}
		return finish(domain.MessageRouteResolved, reason)
	}
	if p.Revoke || p.Reason != "" {
		revokedReply := false
		if taskID == "" && source.ReplyToMessageID != "" {
			request, err := tx.PublicationRequest(source.Scope, source.ReplyToMessageID)
			if err != nil && !errors.Is(err, domain.NotFound) {
				return true, err
			}
			if err == nil && request.State != domain.PublicationSettled {
				if err := p.revokeRequest(tx, events, request); err != nil {
					return true, err
				}
				revokedReply = true
			}
		}
		if taskID != "" {
			if err := p.revokeTask(tx, events, source.Scope, taskID); err != nil {
				return true, err
			}
		}
		if p.Reason != "" && !p.Work {
			return decline(p.Reason)
		}
		if p.Revoke && !p.Work && (p.Repository != "" || p.AmbiguousRepository || !asksForChange(source.Content)) && in.SteerTurnID == "" && in.QueueTurnID == "" && (taskID != "" || revokedReply) {
			return finish(domain.MessageRouteResolved, "工作台不会根据这条消息自动发布。")
		}
		if p.Action == "" {
			if p.Reason != "" {
				return false, publicationNotice(tx, events, source.Scope, taskID, p.Reason)
			}
			return false, nil
		}
	}
	blocked, err := chatWorkBlocked(tx, source)
	if err != nil || blocked {
		return false, err
	}
	if taskID == "" {
		if !p.Work {
			return decline(publicationNoTarget)
		}
		recipients := source.RecipientMemberIDs
		if len(recipients) == 0 {
			ch, err := tx.Channel(source.Scope)
			if err != nil {
				return true, err
			}
			if ch.DefaultChatMemberID != "" {
				recipients = []domain.ID{ch.DefaultChatMemberID}
			}
		}
		proposal := routeproposal.Proposal{Intent: routeproposal.NewWork, GoalSummary: taskRouteTitle(source.Content)}
		sent.Decision, sent.Task, err = admitChatProposal(tx, events, source, recipients, proposal, nil)
		if err != nil {
			return true, err
		}
		if sent.Task != nil {
			taskID = sent.Task.ID
		}
		if err := p.record(tx, events, source, taskID, domain.PublicationInitial); err != nil {
			return true, err
		}
		if sent.Decision != nil {
			return finish(domain.MessageRouteClarification, "请先选择本次任务的负责人。")
		}
		return finish(domain.MessageRouteResolved, "已登记任务安排。")
	}
	task, err := tx.Task(source.Scope, taskID)
	if err != nil {
		return true, err
	}
	if task.PauseState != "" || task.Status != domain.TaskCompleted && task.Status != domain.TaskOpen || task.Mandate == nil ||
		len(source.RecipientMemberIDs) > 0 && !slices.Contains(source.RecipientMemberIDs, task.AssigneeMemberID) ||
		target.ID != "" && target.MemberID != task.AssigneeMemberID {
		return decline("请在任务恢复后向原任务负责人提出发布请求。")
	}
	if target.ID != "" {
		if _, err := taskTargetWake(tx, target); err != nil {
			return true, err
		}
	}
	if in.SteerTurnID != "" {
		return false, p.record(tx, events, source, taskID, domain.PublicationFollowup)
	}
	intent.RouteKind = "task_continue"
	intent.Input.QueueTurnID = in.QueueTurnID
	if task.Status == domain.TaskCompleted && !p.Work {
		if err := linkTaskMessage(tx, source.Scope, taskID, source.ID, domain.LocalUser, "publication_request"); err != nil {
			return true, err
		}
		if err := p.record(tx, events, source, taskID, domain.PublicationCompleted); err != nil {
			return true, err
		}
		return finish(domain.MessageRouteResolved, "工作台已收到发布请求。")
	}
	if _, err := appendChatInput(tx, events, source, taskID, "continue", ""); err != nil {
		return true, err
	}
	if err := p.record(tx, events, source, taskID, domain.PublicationFollowup); err != nil {
		return true, err
	}
	return finish(domain.MessageRouteResolved, "任务已收到新的输入。")
}

func attachPublicationOwner(tx domain.Transaction, events *[]domain.Event, source domain.Message, task domain.Task, local bool) error {
	q, err := tx.PublicationRequest(source.Scope, source.ID)
	if errors.Is(err, domain.NotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if q.TaskID != "" || q.State != domain.PublicationWaiting || q.Source != domain.PublicationInitial {
		return nil
	}
	if !local {
		return domain.Forbidden
	}
	q.TaskID = task.ID
	return bindPublicationTask(tx, events, q)
}

func (p publicationPrompt) addInput(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, id domain.ID, in domain.WorkInput) (domain.TaskWorkInput, error) {
	if !p.Requested() {
		return addWorkInput(tx, events, scope, id, in, domain.Message{})
	}
	task, err := tx.Task(scope, id)
	if err != nil {
		return domain.TaskWorkInput{}, err
	}
	if task.Status == domain.TaskCompleted && !p.Work && in.Constraint == "" && in.ConstraintMode == "" {
		source, err := recordTaskMessage(tx, events, scope, id, domain.LocalUser, domain.SourceUser, in.Content)
		if err != nil {
			return domain.TaskWorkInput{}, err
		}
		if err := linkTaskMessage(tx, scope, id, source.ID, domain.LocalUser, "publication_request"); err != nil {
			return domain.TaskWorkInput{}, err
		}
		out := domain.TaskWorkInput{ID: source.ID, Scope: scope, SourceMessageID: source.ID, TaskID: id, TaskRevision: task.Revision, WorkerMemberID: task.AssigneeMemberID,
			Content: source.Content, Status: "publication_requested", CreatedAt: source.CreatedAt}
		return out, p.record(tx, events, source, id, domain.PublicationCompleted)
	}
	out, err := addWorkInput(tx, events, scope, id, in, domain.Message{})
	if err != nil {
		return out, err
	}
	source, err := tx.Message(scope, out.SourceMessageID)
	if err != nil {
		return out, err
	}
	p.constraint = out.Constraint
	return out, p.record(tx, events, source, id, domain.PublicationFollowup)
}
