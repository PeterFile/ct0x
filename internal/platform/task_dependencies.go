package platform

import (
	"context"
	"errors"
	"slices"

	"agentworkspace/internal/domain"
)

func (s *Service) TaskGraph(ctx context.Context, scope domain.Scope) (domain.TaskGraph, error) {
	return view(ctx, s, func(r domain.Reader) (domain.TaskGraph, error) {
		if _, err := r.Channel(scope); err != nil {
			return domain.TaskGraph{}, err
		}
		return r.TaskGraph(scope)
	})
}

func replaceTaskDependencies(tx domain.Transaction, task domain.Task, ids []domain.ID) error {
	if task.AssigneeMemberID == "" {
		return domain.Problem{Code: domain.Invalid, Message: "请先指定任务负责人，再设置前置任务"}
	}
	if len(ids) > 32 {
		return domain.Problem{Code: domain.Invalid, Message: "每项任务最多设置 32 项直接前置任务"}
	}
	return tx.ReplaceTaskDependencies(task, ids)
}

func (s *Service) SetTaskDependencies(ctx context.Context, scope domain.Scope, id domain.ID, in domain.TaskDependencyInput, m domain.Mutation) (domain.Task, error) {
	return mutateScope(ctx, s, "set_task_dependencies:"+string(id), domain.LocalUser, scope, m, func(tx domain.Transaction, events *[]domain.Event) (domain.Task, error) {
		if in.Expected == nil || in.DependsOn == nil {
			return domain.Task{}, domain.Problem{Code: domain.Invalid, Message: "请同时提供编辑前后的前置任务列表"}
		}
		task, err := tx.TaskView(scope, id)
		if err != nil {
			return domain.Task{}, err
		}
		if task.Assignment == nil || task.Mandate == nil || task.Assignment.MandateID != task.Mandate.ID {
			return domain.Task{}, domain.Problem{Code: domain.PreconditionFailed, Message: "只有已指派且尚未开始的任务可以修改依赖"}
		}
		if _, err := taskAuthority(tx, scope, task); err != nil {
			return domain.Task{}, err
		}
		expected := slices.Clone(in.Expected)
		slices.Sort(expected)
		if !slices.Equal(expected, task.DependsOn) {
			return domain.Task{}, domain.Problem{Code: domain.Conflict, Message: "前置任务已变化，请刷新后重新编辑"}
		}
		if err := replaceTaskDependencies(tx, task.Task, in.DependsOn); err != nil {
			return domain.Task{}, err
		}
		emit(events, domain.EventTask, scope, id)
		updated, err := tx.TaskView(scope, id)
		return updated.Task, err
	})
}

func (s *Service) RestoreTask(ctx context.Context, scope domain.Scope, id domain.ID, in domain.RestoreTaskInput, m domain.Mutation) (domain.Task, error) {
	return mutateScope(ctx, s, "restore_task:"+string(id), domain.LocalUser, scope, m, func(tx domain.Transaction, events *[]domain.Event) (domain.Task, error) {
		if (in.CancelledAt == nil) == (in.ActiveAttemptID == "") {
			return domain.Task{}, domain.Problem{Code: domain.Invalid, Message: "请选择要重试的失败记录或要恢复的停止记录"}
		}
		task, err := tx.TaskView(scope, id)
		if err != nil {
			return domain.Task{}, err
		}
		stopped := task.Status == domain.TaskStopped && in.CancelledAt != nil && task.CancelledAt != nil && task.CancelledAt.Equal(*in.CancelledAt)
		failed := task.Status == domain.TaskFailed && task.Startable && in.ActiveAttemptID != "" && task.ActiveAttemptID == in.ActiveAttemptID
		if !stopped && !failed {
			return domain.Task{}, domain.Problem{Code: domain.Conflict, Message: "任务状态已变化，请刷新后查看最新进展"}
		}
		policy, err := policy(tx, scope)
		if err != nil {
			return domain.Task{}, err
		}
		owner, err := tx.Member(scope, task.AssigneeMemberID)
		if err != nil {
			return domain.Task{}, err
		}
		eligible, err := eligibleWorker(tx, scope, policy, id)
		if err != nil {
			return domain.Task{}, err
		}
		if !eligible(owner) {
			return domain.Task{}, ownerUnavailable
		}
		if stopped {
			err = restoreStoppedTask(tx, events, scope, task.Task, policy)
		} else {
			_, err = startAttempt(tx, events, scope, id, domain.AttemptInput{})
		}
		if err != nil {
			return domain.Task{}, err
		}
		updated, err := tx.TaskView(scope, id)
		return updated.Task, err
	})
}

func restoreStoppedTask(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, t domain.Task, p domain.Policy) error {
	if len(t.RepositoryIDs) != 0 {
		if _, err := selectedTaskSources(tx, t, t.AssigneeMemberID); err != nil {
			return err
		}
	}
	pending, err := tx.TaskWorkPending(domain.Attempt{ProjectID: scope.ProjectID, ChannelID: scope.ChannelID, TaskID: t.ID, TaskRevision: t.Revision})
	if err != nil {
		return err
	}
	if pending {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "原任务仍有运行或待核对的操作，处理后才能恢复"}
	}
	prior, err := tx.RestoreCancelledTask(t)
	if errors.Is(err, domain.NotFound) {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "原任务缺少可恢复的指派记录"}
	}
	if err != nil {
		return err
	}
	if _, err := authoritySourceCurrent(tx, scope, prior.OriginMessageID); err != nil {
		return err
	}
	auth := admissionAuthority{source: prior.OriginMessageID, kind: domain.ExplicitAuthority, generation: prior.AuthorityGeneration + 1}
	_, assignment, err := assignAuthorized(tx, scope, t, t.AssigneeMemberID, p, auth)
	if err != nil {
		return err
	}
	inputs, err := tx.RestorePendingTaskInputs(prior, assignment)
	if err != nil {
		return err
	}
	if err := tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: scope, ActorID: domain.LocalUser, Type: "task_restored", EntityType: "task", EntityID: t.ID, CreatedAt: now(), Payload: auditPayload(map[string]any{
		"cancelled_at": t.CancelledAt, "cancel_reason": t.CancelReason, "previous_assignment_mandate": prior.ID,
		"assignment_id": assignment.ID, "restored_input_ids": inputs,
	})}); err != nil {
		return err
	}
	notice, err := recordTaskMessage(tx, events, scope, t.ID, domain.Platform, domain.SourcePlatform, "已恢复任务，请按原要求继续并核对已完成的工作")
	if err != nil {
		return err
	}
	if _, err := enqueue(tx, events, notice, assignment.MemberID, domain.Wakeup{Reason: "authorized_work", TaskID: t.ID, AssignmentID: assignment.ID}); err != nil {
		return err
	}
	current, err := tx.Task(scope, t.ID)
	if err != nil {
		return err
	}
	if current.PauseState != "" {
		_, err = setTaskPause(tx, events, scope, current, domain.LocalUser, false, "", nil)
		return err
	}
	emit(events, domain.EventTask, scope, t.ID)
	return nil
}
