package platform

import (
	"errors"
	"fmt"

	"agentworkspace/internal/domain"
)

func resumeIncompleteDelivery(tx domain.Transaction, events *[]domain.Event, task domain.TaskDetails, turn domain.Turn) error {
	scope := turn.Scope
	id := domain.ID(fmt.Sprintf("delivery-followup:%s:%d", task.Assignment.ID, task.Revision))
	if _, err := tx.Wakeup(id); !errors.Is(err, domain.NotFound) {
		if err != nil {
			return err
		}
		return announceRemainingWork(tx, events, task, turn)
	}
	p, err := taskAuthority(tx, scope, task)
	if err != nil {
		return err
	}
	p = discussionPolicy(delegationPolicy(p, task))
	const request = "整体交付尚未确认。请对照用户原始需求和已有报告，补派或接手遗漏的工作，集成并验证。已完成的部分无需重做。交回完整结果或说明阻塞原因。"
	_, err = enqueueTaskFollowup(tx, events, turn, task, p, id, "task_resume", request)
	return err
}

func enqueueTaskFollowup(tx domain.Transaction, events *[]domain.Event, turn domain.Turn, task domain.TaskDetails, p domain.Policy, id domain.ID, reason, content string) (rootBudgetStop, error) {
	scope := turn.Scope
	parent, err := tx.RootBudgetActivity(scope, turn.DeliveryID)
	if err != nil {
		return rootBudgetStop{}, err
	}
	wake := domain.Wakeup{ID: id, Scope: scope, MemberID: turn.MemberID, TaskID: task.ID, AssignmentID: task.Assignment.ID, Reason: reason, State: domain.WakeupPending}
	activity, stop, err := prepareRootBudgetEdge(tx, events, parent, turn.MemberID, turn.MemberID, wake, rootBudgetFollowup, p)
	if err != nil || stop.stopped() {
		return stop, err
	}
	msg, err := tx.InsertMessage(domain.Message{ID: newID(), Scope: scope, TaskID: task.ID, SubareaID: task.ID, SenderID: domain.Platform, SourceKind: domain.SourcePlatform, Background: true, CreatedAt: now(), Content: content})
	if err != nil {
		return stop, err
	}
	delivery := domain.Delivery{ID: newID(), Scope: scope, MessageID: msg.ID, RecipientMemberID: turn.MemberID, State: domain.DeliveryQueued, CreatedAt: now()}
	if err = tx.InsertDelivery(delivery); err != nil {
		return stop, err
	}
	if err = bindRootBudgetDelivery(tx, activity, delivery); err != nil {
		return stop, err
	}
	wake.DeliveryID, wake.CreatedAt, wake.UpdatedAt = delivery.ID, delivery.CreatedAt, delivery.CreatedAt
	if err = tx.SaveWakeup(wake); err != nil {
		return stop, err
	}
	emit(events, domain.EventDelivery, scope, delivery.ID)
	emit(events, domain.EventTask, scope, task.ID)
	return stop, nil
}

func announceRemainingWork(tx domain.Transaction, events *[]domain.Event, task domain.TaskDetails, turn domain.Turn) error {
	id := domain.ID("delivery-gap:" + string(turn.ID))
	if _, err := tx.Message(turn.Scope, id); !errors.Is(err, domain.NotFound) {
		return err
	}
	_, err := insertMessage(tx, events, domain.Message{ID: id, Scope: turn.Scope, TaskID: task.ID, SenderID: domain.Platform, SourceKind: domain.SourcePlatform, Content: "整体交付仍未确认，任务保持开放。请在子区查看缺口并继续处理。", CreatedAt: now()})
	return err
}
