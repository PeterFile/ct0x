package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"agentworkspace/internal/coordination/publication"
	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func (s *Service) CreateSubarea(ctx context.Context, scope domain.Scope, in domain.SubareaInput, m domain.Mutation) (domain.Task, error) {
	repositories, selectionErr := s.selectTaskRepositories(ctx, scope, in.RepositoryIDs)
	var prompt publicationPrompt
	if selectionErr == nil {
		prompt = s.publicationPrompt(ctx, scope, publication.Task(in.TaskInput), repositories)
	}
	return mutateScope(ctx, s, "create_subarea", domain.LocalUser, scope, m, func(tx domain.Transaction, events *[]domain.Event) (domain.Task, error) {
		if selectionErr != nil {
			return domain.Task{}, selectionErr
		}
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
		task, err := createTask(tx, events, scope, in.TaskInput, repositories)
		if err != nil {
			return task, err
		}
		if in.InitialBudgetUSD != nil {
			if err := setInitialTaskBudget(tx, events, task.ID, *in.InitialBudgetUSD); err != nil {
				return task, err
			}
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
		queued, err := queueNewTask(tx, events, scope, task, assignment, result.Message)
		if err != nil {
			return queued, err
		}
		queued.InitialBudgetUSD = in.InitialBudgetUSD
		return queued, prompt.record(tx, events, result.Message, task.ID, domain.PublicationInitial)
	})
}

var ownerUnavailable = domain.Problem{Code: domain.PreconditionFailed, Message: "原负责人当前不可用，请检查成员和 Agent，或明确指定接手人"}

func (s *Service) SyncMessage(ctx context.Context, scope domain.Scope, id domain.ID, in domain.SyncMessageInput, m domain.Mutation) (domain.TaskWorkInput, error) {
	return mutateScope(ctx, s, "sync_message:"+string(id), domain.LocalUser, scope, m, func(tx domain.Transaction, events *[]domain.Event) (domain.TaskWorkInput, error) {
		source, err := tx.Message(scope, id)
		if err != nil {
			return domain.TaskWorkInput{}, err
		}
		if !localRouteTextInScope(scope, source) || source.SubareaID != "" {
			return domain.TaskWorkInput{}, domain.Forbidden
		}
		return appendChatInput(tx, events, source, in.TaskID, "sync", "")
	})
}

func validateTaskInputSize(content string) error {
	const maxBytes = 8192
	if len(content) > maxBytes {
		return domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf("参数 content 有 %d 个 UTF-8 字节，负责人追加输入最多允许 %d 字节，请拆分后发送", len(content), maxBytes)}
	}
	return nil
}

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
	if err := validateTaskInputSize(source.Content); err != nil {
		return out, err
	}
	if task.Status == domain.TaskCompleted && (action == "continue" || action == "append") {
		if err := reopenTask(tx, events, source.Scope, task, nextOwner); err != nil {
			return out, err
		}
		task, err = tx.Task(source.Scope, target)
		if err != nil {
			return out, err
		}
	}
	if task.Status != domain.TaskOpen && action == "sync" {
		return out, domain.Problem{Code: domain.Conflict, Message: "请选择活跃的子区"}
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
	if (action == "sync" || action == "append") && source.SubareaID != target {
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

func (s *Service) SetTaskPause(ctx context.Context, scope domain.Scope, id domain.ID, paused bool, m domain.Mutation) (domain.Task, error) {
	action := "resume"
	if paused {
		action = "pause"
	}
	var signals []domain.Turn
	result, err := mutateScope(ctx, s, action+"_task:"+string(id), domain.LocalUser, scope, m, func(tx domain.Transaction, events *[]domain.Event) (domain.Task, error) {
		task, err := tx.Task(scope, id)
		if err != nil {
			return task.Task, err
		}
		return setTaskPause(tx, events, scope, task, domain.LocalUser, paused, "", &signals)
	})
	if err == nil {
		s.signalCancellation(ctx, signals)
	}
	return result, err
}

func setTaskPause(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, task domain.TaskDetails, actor domain.ID, paused bool, correction string, signals *[]domain.Turn) (domain.Task, error) {
	if task.Status != domain.TaskOpen || task.Assignment == nil {
		return task.Task, domain.Conflict
	}
	if !paused && task.PauseState == domain.TaskPauseRequested {
		return task.Task, domain.Problem{Code: domain.PreconditionFailed, Message: "已请求暂停，请等到子区已暂停后再继续工作"}
	}
	if len(correction) > 8192 {
		return task.Task, domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf("参数 correction 超过 8192 UTF-8 字节上限（当前 %d 字节，%d 字符），请精简纠偏说明", len(correction), utf8.RuneCountInString(correction))}
	}
	if correction != "" {
		note, err := recordTaskMessage(tx, events, scope, task.ID, actor, domain.SourceMember, correction)
		if err != nil {
			return task.Task, err
		}
		if err := linkTaskMessage(tx, scope, task.ID, note.ID, actor, "correction"); err != nil {
			return task.Task, err
		}
	}
	if paused && task.PauseState != domain.TaskPaused {
		if err := revokePublication(tx, events, scope, task.ID); err != nil {
			return task.Task, err
		}
		turns, err := interruptTaskTurns(tx, events, scope, task.ID)
		if err != nil {
			return task.Task, err
		}
		*signals = turns
	}
	if (task.PauseState != "") != paused {
		event := "resumed"
		var interrupted domain.ID
		if paused {
			event = "pause_requested"
			for _, turn := range *signals {
				if turn.MemberID == task.AssigneeMemberID {
					interrupted = turn.ID
				}
			}
		}
		var notice domain.Message
		if !paused && task.ActiveAttemptID != "" {
			previous, err := tx.Attempt(scope.ProjectID, task.ActiveAttemptID)
			if err != nil {
				return task.Task, err
			}
			interrupted, err := tx.InterruptedByPause(previous)
			if err != nil {
				return task.Task, err
			}
			if previous.State == domain.RunSucceeded || interrupted {
				pending, err := tx.TaskWorkPending(previous)
				if err != nil {
					return task.Task, err
				}
				if !pending {
					notice, err = recordTaskMessage(tx, events, scope, task.ID, domain.Platform, domain.SourcePlatform, "已恢复，请按子区中的补充说明继续工作")
					if err != nil {
						return task.Task, err
					}
					if _, err := enqueue(tx, events, notice, task.AssigneeMemberID, domain.Wakeup{Reason: "task_resume", TaskID: task.ID, AssignmentID: task.Assignment.ID}); err != nil {
						return task.Task, err
					}
				}
			}
		}
		if err := tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: scope, ActorID: actor, Type: event, EntityType: "task_pause", EntityID: task.ID, Payload: auditPayload(map[string]domain.ID{"interrupted_turn_id": interrupted, "notice_id": notice.ID, "assignment_id": task.Assignment.ID}), CreatedAt: now()}); err != nil {
			return task.Task, err
		}
		emit(events, domain.EventTask, scope, task.ID)
	}
	updated, err := tx.TaskView(scope, task.ID)
	return updated.Task, err
}

func coordinateTask(tx domain.Transaction, events *[]domain.Event, a access, in domain.ToolCoordinateTaskInput, signals *[]domain.Turn) (domain.Task, error) {
	if a.wakeup.TaskID != "" || a.turn.AcceptedAt == nil {
		return domain.Task{}, domain.Forbidden
	}
	if in.Action == "cancel" {
		return domain.Task{}, domain.Problem{Code: domain.Forbidden, Message: "成员无权使用 action=cancel 取消任务。仅可使用 append、pause 或 resume 协调任务。"}
	}
	if in.TaskID == "" {
		return domain.Task{}, domain.Problem{Code: domain.Invalid, Message: "参数 task_id 不能为空，请指定要协调的任务 ID"}
	}
	if in.Correction != "" && in.Action != "pause" {
		return domain.Task{}, domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf("参数 correction 仅允许在 action=pause 时传入，当前 action=%q，请移除 correction", in.Action)}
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
	if in.Action == "pause" {
		return setTaskPause(tx, events, scope, task, a.member.ID, true, strings.TrimSpace(in.Correction), signals)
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
	switch in.Action {
	case "resume":
		return setTaskPause(tx, events, scope, task, a.member.ID, false, "", signals)
	case "append":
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
	default:
		return task.Task, domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf("参数 action=%q 无效，允许值为：append、pause、resume", in.Action)}
	}
}
