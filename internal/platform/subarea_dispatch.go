package platform

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func (s *Service) CreateSubarea(ctx context.Context, scope domain.Scope, in domain.SubareaInput, m domain.Mutation) (domain.Task, error) {
	return mutateScope(ctx, s, "create_subarea", domain.LocalUser, scope, m, func(tx domain.Transaction, events *[]domain.Event) (domain.Task, error) {
		setup, err := s.channelSetup(tx, scope)
		if err != nil {
			return domain.Task{}, err
		}
		if in.AssigneeMemberID == "" {
			in.AssigneeMemberID = setup.channel.DefaultChatMemberID
		}
		if in.AssigneeMemberID == "" {
			return domain.Task{}, domain.Problem{Code: domain.Invalid, Message: "请选择子区负责人"}
		}
		workers, err := availableWorkers(tx, scope, setup.policy, []domain.ID{in.AssigneeMemberID})
		if err != nil {
			return domain.Task{}, err
		}
		if len(workers) != 1 {
			return domain.Task{}, ownerUnavailable
		}
		task, err := createTask(tx, events, scope, in.TaskInput)
		if err != nil {
			return task, err
		}
		parts := []string{in.Title, in.Description, in.Requirement}
		text := strings.Join(slices.DeleteFunc(parts, func(v string) bool { return strings.TrimSpace(v) == "" }), "\n")
		result, err := sendMessage(tx, events, scope, domain.MessageInput{SubareaID: task.ID, TaskID: task.ID, Content: text, References: in.References}, domain.LocalUser, domain.SourceUser)
		if err != nil {
			return task, err
		}
		_, assignment, err := assignAuthorized(tx, scope, task, task.AssigneeMemberID, setup.policy, admissionAuthority{source: result.Message.ID, kind: domain.ExplicitAuthority, generation: 1})
		if err != nil {
			return task, err
		}
		if err := seedTask(tx, events, scope, task, assignment, result.Message); err != nil {
			return task, err
		}
		task.Status = domain.TaskQueued
		return task, nil
	})
}

var ownerUnavailable = domain.Problem{Code: domain.PreconditionFailed, Message: "原负责人当前不可用，请检查成员和运行器，或明确指定接手人"}

func appendChatInput(tx domain.Transaction, events *[]domain.Event, source domain.Message, target domain.ID, action string, nextOwner domain.ID) (domain.TaskWorkInput, error) {
	var out domain.TaskWorkInput
	record := domain.IdempotencyRecord{Operation: "forward_task_input", ActorID: domain.LocalUser, ScopeID: target, Key: string(source.ID), PayloadSHA256: hash(source.Content), CreatedAt: now()}
	task, err := tx.Task(source.Scope, target)
	if err != nil {
		return out, err
	}
	prior, err := tx.ReserveIdempotency(record)
	if err != nil {
		return out, err
	}
	if prior != nil {
		err = json.Unmarshal(prior.Result, &out)
		return out, err
	}
	if len(source.Content) > 8192 {
		return out, domain.Problem{Code: domain.Invalid, Message: "追加内容超过 8192 字节，请拆分后发送"}
	}
	if task.Status == domain.TaskCompleted && (action == "continue" || action == "append") {
		if err := reopenTask(tx, source.Scope, task, nextOwner); err != nil {
			return out, err
		}
		task, err = tx.Task(source.Scope, target)
		if err != nil {
			return out, err
		}
	}
	if err := activeChatAssignment(task); err != nil {
		return out, err
	}
	if task.Mandate.OriginMessageID == source.ID {
		return out, domain.Conflict
	}
	member, err := tx.Member(source.Scope, task.Assignment.MemberID)
	if err != nil {
		return out, err
	}
	if member.Status != domain.MemberActive {
		return out, domain.PreconditionFailed
	}
	input := source
	if action == "append" && source.SubareaID != target {
		input = quotedMessage(source.Scope, domain.LocalUser, domain.SourceUser, source.Content, source)
		input.SubareaID, input.TaskID = target, target
		input.References, err = messageReferences(tx, source.Scope, source.References)
		if err != nil {
			return out, err
		}
		input, err = insertMessage(tx, events, input)
		if err != nil {
			return out, err
		}
	}
	in := domain.WorkInput{Content: source.Content}
	if action == "supplement" {
		in.Constraint, in.ConstraintMode = source.Content, domain.AppendWorkConstraint
		in.DirectoryLimit = domain.WorkDirectoryUnchanged
		if p, found, err := messageRouteProposal(tx, source); err != nil {
			return out, err
		} else if found {
			in.DirectoryLimit = workDirectoryLimit(p.Workspace.Limit)
		}
	}
	out, err = addWorkInput(tx, events, source.Scope, target, in, input)
	if err != nil {
		return out, err
	}
	if input.ID == source.ID && action == "append" {
		emitMessage(events, source)
	}
	record.Result = auditPayload(out)
	return out, tx.CompleteIdempotency(record)
}

func coordinateTask(tx domain.Transaction, events *[]domain.Event, a access, in domain.ToolCoordinateTaskInput) (domain.Task, error) {
	if a.wakeup.TaskID != "" || a.turn.AcceptedAt == nil {
		return domain.Task{}, domain.Forbidden
	}
	if in.TaskID == "" || in.Action != "append" {
		return domain.Task{}, domain.Invalid
	}
	messages, err := runBatchMessages(tx, a.turn)
	if err != nil {
		return domain.Task{}, err
	}
	scope := a.turn.Scope
	task, err := tx.Task(scope, in.TaskID)
	if err != nil {
		return domain.Task{}, err
	}
	ch, err := tx.Channel(scope)
	if err != nil {
		return domain.Task{}, err
	}
	var source domain.Message
	for _, item := range messages {
		if item.SubareaID != "" {
			if item.SubareaID != task.ID || task.AssigneeMemberID != a.member.ID || in.Action != "append" {
				return task.Task, domain.Forbidden
			}
		} else if ch.DefaultChatMemberID != a.member.ID {
			return task.Task, domain.Forbidden
		}
		if item.ID == in.SourceMessageID && localRouteTextInScope(scope, item) {
			source = item
		}
	}
	if source.ID == "" {
		return task.Task, domain.Forbidden
	}
	blocked, err := chatWorkBlocked(tx, source)
	if err != nil {
		return task.Task, err
	}
	if blocked {
		return task.Task, domain.Forbidden
	}
	record := admissionRecord(source)
	prior, err := tx.ReserveIdempotency(record)
	if err != nil {
		return task.Task, err
	}
	if prior != nil {
		var admitted chatAdmission
		if err := json.Unmarshal(prior.Result, &admitted); err != nil {
			return task.Task, err
		}
		if admitted.Task == nil || admitted.Task.ID != task.ID {
			return task.Task, domain.Problem{Code: domain.Conflict, Message: "这条原话已有任务安排，请勿重复派工"}
		}
		return *admitted.Task, nil
	}
	if _, err := appendChatInput(tx, events, source, task.ID, "append", ""); err != nil {
		return task.Task, err
	}
	updated, err := tx.TaskView(scope, in.TaskID)
	if err != nil {
		return task.Task, err
	}
	record.Result = auditPayload(chatAdmission{Route: routeproposal.Proposal{Intent: routeproposal.ContinueTask, TaskID: task.ID}, Task: &updated.Task})
	return updated.Task, tx.CompleteIdempotency(record)
}
