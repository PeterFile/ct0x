package platform

import (
	"context"
	"slices"
	"strings"

	"agentworkspace/internal/domain"
)

const (
	delegateReplyPrefix      = "delegate_reply:"
	discussionFollowupPrefix = discussionInvitation + ":"
)

func queuedDelegateTurn(reason string) domain.ID {
	for _, prefix := range []string{delegateReplyPrefix, discussionFollowupPrefix} {
		if id, ok := strings.CutPrefix(reason, prefix); ok {
			return domain.ID(id)
		}
	}
	return ""
}

func driverSessionID(t domain.Turn, w domain.Wakeup) domain.ID {
	if usesTaskLocalContext(w.Reason) {
		return t.ID
	}
	return t.SessionID
}

func (s *Service) RunTargets(ctx context.Context, scope domain.Scope) (domain.Page[domain.RunTarget], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.RunTarget], error) {
		out := domain.Page[domain.RunTarget]{Items: []domain.RunTarget{}}
		if scope.ChannelID == "" || scope.ProjectID == "" {
			return out, domain.Invalid
		}
		if err := requireActiveScope(r, scope); err != nil {
			return out, err
		}
		active, err := r.ActiveTurns()
		if err != nil {
			return out, err
		}
		driver, err := s.steerProvider(r, scope.ProjectID)
		if err != nil {
			return out, err
		}
		for _, t := range active {
			if t.Scope != scope || t.TaskID == "" || t.State != domain.RunRunning && t.State != domain.RunStarting && t.State != domain.RunCancelRequested {
				continue
			}
			w, err := authorizedTargetWake(r, t)
			if staleMessageRoute(err) {
				continue
			}
			if err != nil {
				return out, err
			}
			target := domain.RunTarget{TurnID: t.ID, MemberID: t.MemberID, TaskID: t.TaskID, State: t.State, Delegated: usesTaskLocalContext(w.Reason)}
			if !target.Delegated && t.AcceptedAt != nil {
				route, err := r.TurnRoute(t.ID)
				if err != nil {
					return out, err
				}
				model := routeModel(route)
				target.CurrentModel = &model
				x, err := r.CurrentExecutorSwitch(w.AssignmentID)
				if err != nil {
					return out, err
				}
				if x.TurnID == t.ID && x.AttemptID == w.AttemptID && x.Pending() {
					target.PendingSwitch = &x.ExecutorSwitch
				}
			}
			if t.State == domain.RunCancelRequested && (target.PendingSwitch == nil || target.PendingSwitch.Status != domain.SwitchStopping) {
				continue
			}
			if t.State == domain.RunRunning && driver != nil && t.ReplyMessageID == "" {
				_, target.Steerable = driver.ActiveSteerTarget(driverSessionID(t, w), t.ClaimToken)
			}
			out.Items = append(out.Items, target)
		}
		return out, nil
	})
}

type activeDelegate struct {
	turn domain.Turn
	wake domain.Wakeup
}

func (a activeDelegate) deliveryOutcome(d domain.Delivery) domain.RecipientDeliveryOutcome {
	receipt := deliveredOutcome(d)
	if a.turn.ID != "" {
		receipt.Status = domain.DeliveryOutcomeQueued
		receipt.Reason = "将在当前委派结束后继续答复"
	}
	return receipt
}

func activeDelegates(r domain.Reader, scope domain.Scope, task domain.ID, recipients []domain.ID) (map[domain.ID]activeDelegate, error) {
	if task == "" || len(recipients) == 0 {
		return nil, nil
	}
	active, err := r.ActiveTurns()
	if err != nil {
		return nil, err
	}
	targets := make(map[domain.ID]activeDelegate)
	for _, t := range active {
		if t.Scope != scope || t.TaskID != task || !slices.Contains(recipients, t.MemberID) {
			continue
		}
		w, err := r.Wakeup(t.WakeupID)
		if err != nil {
			return nil, err
		}
		if usesTaskLocalContext(w.Reason) {
			targets[t.MemberID] = activeDelegate{t, w}
		}
	}
	return targets, nil
}

func followupTask(task, area domain.ID) domain.ID {
	if area != "" {
		return area
	}
	return task
}

func messageTaskTarget(r domain.Reader, scope domain.Scope, in *domain.MessageInput) (domain.Turn, error) {
	if len(in.RecipientMemberIDs) > maxChatRecipients {
		return domain.Turn{}, domain.Invalid
	}
	in.RecipientMemberIDs = discussionRecipients(in.RecipientMemberIDs)
	if in.SteerTurnID != "" && (in.QueueTurnID != "" || len(in.AttachmentIDs) > 0 || in.ReplyToMessageID != "" || len(in.References) > 0) {
		return domain.Turn{}, domain.Problem{Code: domain.Invalid, Message: "插话只支持纯文本，请改为排队发送"}
	}
	target := in.QueueTurnID
	if in.SteerTurnID != "" {
		target = in.SteerTurnID
	}
	var t domain.Turn
	var err error
	if target != "" {
		t, err = r.Turn(target)
		if err != nil {
			return t, err
		}
		if t.Scope != scope || t.TaskID == "" && in.QueueTurnID != "" {
			return t, domain.Forbidden
		}
		if t.TaskID == "" {
			return domain.Turn{}, nil
		}
	} else {
		task := followupTask(in.TaskID, in.SubareaID)
		targets, err := activeDelegates(r, scope, task, in.RecipientMemberIDs)
		if err != nil {
			return t, err
		}
		if len(targets) == 0 {
			return t, nil
		}
		if len(in.RecipientMemberIDs) > 1 {
			for _, id := range in.RecipientMemberIDs {
				if match, ok := targets[id]; ok {
					return match.turn, nil
				}
			}
			return t, nil
		}
		t = targets[in.RecipientMemberIDs[0]].turn
	}
	if in.TaskID != "" && in.TaskID != t.TaskID || in.SubareaID != "" && in.SubareaID != t.TaskID ||
		len(in.RecipientMemberIDs) > 1 || len(in.RecipientMemberIDs) == 1 && in.RecipientMemberIDs[0] != t.MemberID {
		return t, domain.Forbidden
	}
	if in.SteerTurnID != "" {
		w, err := taskTargetWake(r, t)
		if err != nil {
			return t, err
		}
		if !usesTaskLocalContext(w.Reason) {
			if err := validateTaskInputSize(in.Content); err != nil {
				return t, err
			}
		}
	}
	in.TaskID = t.TaskID
	in.RecipientMemberIDs = []domain.ID{t.MemberID}
	return t, nil
}

func taskTargetWake(r domain.Reader, t domain.Turn) (domain.Wakeup, error) {
	if t.State != domain.RunStarting && t.State != domain.RunRunning && t.State != domain.RunSucceeded {
		return domain.Wakeup{}, domain.Problem{Code: domain.Conflict, Message: "原执行已中断或正在核对，请在任务恢复后发送"}
	}
	return authorizedTargetWake(r, t)
}

func authorizedTargetWake(r domain.Reader, t domain.Turn) (domain.Wakeup, error) {
	w, err := r.Wakeup(t.WakeupID)
	if err != nil {
		return w, err
	}
	task, err := r.Task(t.Scope, t.TaskID)
	if err != nil {
		return w, err
	}
	if task.Status != domain.TaskOpen || task.PauseState != "" || task.Assignment == nil || task.Mandate == nil || task.Assignment.ID != w.AssignmentID ||
		w.TaskID != t.TaskID || w.MemberID != t.MemberID || w.Scope != t.Scope ||
		!usesTaskLocalContext(w.Reason) && task.Assignment.MemberID != t.MemberID {
		return w, domain.Problem{Code: domain.Conflict, Message: "原任务已暂停、结束或重新分工，请查看最新进展"}
	}
	p, err := taskAuthority(r, t.Scope, task)
	if err != nil {
		return w, err
	}
	member, err := r.Member(t.Scope, t.MemberID)
	if err != nil {
		return w, err
	}
	if member.Status != domain.MemberActive || member.TaskID != "" && member.TaskID != task.ID || !policyWorkerAllowed(p, member.ID) {
		return w, domain.Forbidden
	}
	if usesTaskLocalContext(w.Reason) {
		_, err = delegatedWake(r, w, task, p)
	}
	if err == nil && isDiscussionWake(w.Reason) {
		err = checkDiscussionWake(r, w)
	}
	return w, err
}

func queueTaskMessage(tx domain.Transaction, events *[]domain.Event, m domain.Message, t domain.Turn) ([]domain.Delivery, error) {
	w, err := taskTargetWake(tx, t)
	if err != nil {
		return nil, err
	}
	if !usesTaskLocalContext(w.Reason) {
		_, err := appendChatInput(tx, events, m, t.TaskID, "continue", "")
		return nil, err
	}
	d, err := enqueueFollowup(tx, events, m, t.MemberID, "message", activeDelegate{t, w})
	if err != nil {
		return nil, err
	}
	return []domain.Delivery{d}, nil
}

func enqueueFollowup(tx domain.Transaction, events *[]domain.Event, m domain.Message, member domain.ID, reason string, active activeDelegate) (domain.Delivery, error) {
	if active.turn.ID == "" {
		return enqueue(tx, events, m, member, domain.Wakeup{Reason: reason})
	}
	if err := linkTaskMessage(tx, m.Scope, active.turn.TaskID, m.ID, m.SenderID, "delegate_reply"); err != nil {
		return domain.Delivery{}, err
	}
	origin := queuedDelegateTurn(active.wake.Reason)
	if origin == "" {
		origin = active.turn.ID
	}
	prefix := delegateReplyPrefix
	if reason == discussionInvitation {
		prefix = discussionFollowupPrefix
	}
	wake := domain.Wakeup{TaskID: active.turn.TaskID, AssignmentID: active.wake.AssignmentID, Reason: prefix + string(origin)}
	return enqueue(tx, events, m, member, wake)
}

func queuedDelegation(r domain.Reader, w domain.Wakeup, task domain.TaskDetails, p domain.Policy) (domain.WorkDelegation, error) {
	turn, err := r.Turn(queuedDelegateTurn(w.Reason))
	if err != nil {
		return domain.WorkDelegation{}, err
	}
	if turn.Scope != w.Scope || turn.TaskID != w.TaskID || turn.MemberID != w.MemberID || turn.State != domain.RunSucceeded || turn.CancelRequestedAt != nil {
		return domain.WorkDelegation{}, domain.PreconditionFailed
	}
	origin, err := r.Wakeup(turn.WakeupID)
	if err != nil {
		return domain.WorkDelegation{}, err
	}
	if origin.Scope != w.Scope || origin.MemberID != w.MemberID || origin.TaskID != w.TaskID || origin.AssignmentID != w.AssignmentID ||
		origin.State != domain.WakeupSettled || queuedDelegateTurn(origin.Reason) != "" {
		return domain.WorkDelegation{}, domain.PreconditionFailed
	}
	d, err := delegatedWake(r, origin, task, p)
	if err != nil {
		return d, err
	}
	if d.Status != "active" && d.Status != "reported" {
		return d, domain.PreconditionFailed
	}
	return d, delegationOwnerReady(r, task, d)
}
