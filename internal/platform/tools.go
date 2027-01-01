package platform

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

type access struct {
	turn       domain.Turn
	trigger    domain.Message
	wakeup     domain.Wakeup
	discussion discussionStage
	member     domain.Member
	task       domain.TaskDetails
	policy     domain.Policy
	attempt    domain.Attempt
	delegation *domain.WorkDelegation
	botSkills  []domain.SkillSnapshot
}

func tokenGeneration(t domain.Turn) int64 {
	value, _ := strconv.ParseUint(t.ClaimToken[:15], 16, 64)
	return int64(value)
}

func executionIdentity(t domain.Turn, w domain.Wakeup) domain.ExecutionIdentity {
	return domain.ExecutionIdentity{Scope: t.Scope, MemberID: t.MemberID, SessionID: t.SessionID, TurnID: t.ID, TaskID: w.TaskID,
		AttemptID: w.AttemptID, AssignmentID: w.AssignmentID, Generation: tokenGeneration(t), ClaimToken: t.ClaimToken, Process: t.Process}
}

func toolActive(t domain.Turn) bool {
	return len(t.ClaimToken) == 64 && t.Process.PID > 1 && (t.State == domain.RunRunning || t.State == domain.RunStarting)
}

func (s *Service) AuthenticateMember(ctx context.Context, token string) (domain.ExecutionIdentity, error) {
	return view(ctx, s, func(r domain.Reader) (domain.ExecutionIdentity, error) {
		active, err := r.ActiveTurns()
		if err != nil {
			return domain.ExecutionIdentity{}, err
		}
		for _, t := range active {
			if toolActive(t) && subtle.ConstantTimeCompare([]byte(t.ClaimToken), []byte(token)) == 1 {
				w, err := r.Wakeup(t.WakeupID)
				if err != nil {
					return domain.ExecutionIdentity{}, err
				}
				if _, err := r.Session(t.Scope, t.SessionID); err != nil {
					return domain.ExecutionIdentity{}, err
				}
				return executionIdentity(t, w), nil
			}
		}
		return domain.ExecutionIdentity{}, domain.Unauthorized
	})
}

func (s *Service) ObserveMCP(ctx context.Context, id domain.ExecutionIdentity) {
	binding, ok := s.providerRuns.Load(id.ClaimToken)
	if !ok {
		return
	}
	run := binding.(*providerRunBinding)
	if run.mcp.Load() {
		return
	}
	if id.Process.PID > 1 && run.process == id.Process {
		run.mcp.Store(true)
		return
	}
	_ = s.read(ctx, func(r domain.Reader) error {
		a, err := boundAccess(r, id)
		if err != nil {
			return err
		}
		if run.process == a.turn.Process {
			run.mcp.Store(true)
		}
		return nil
	})
}

func boundAccess(r domain.Reader, id domain.ExecutionIdentity) (access, error) {
	var a access
	t, err := r.Turn(id.TurnID)
	if err != nil || !toolActive(t) {
		return a, domain.Unauthorized
	}
	w, err := r.Wakeup(t.WakeupID)
	if err != nil {
		return a, err
	}
	if subtle.ConstantTimeCompare([]byte(t.ClaimToken), []byte(id.ClaimToken)) != 1 {
		return a, domain.Unauthorized
	}
	actual := executionIdentity(t, w)
	actual.ClaimToken, id.ClaimToken = "", ""
	if actual != id {
		return a, domain.Invalid
	}
	a.turn, a.wakeup = t, w
	return a, nil
}

func memberAllowsTool(member domain.Member, tool domain.ToolName) bool {
	return tool == domain.ToolReadHistory || tool == domain.ToolConfirmWorkInput ||
		len(member.Tools) == 0 || slices.Contains(member.Tools, tool)
}

func memberAccess(r domain.Reader, id domain.ExecutionIdentity, tool domain.ToolName) (access, error) {
	a, err := boundMemberAccess(r, id, tool)
	if err != nil {
		return a, err
	}
	return currentMemberAccess(r, a)
}

func (s *Service) ListMemberTools(ctx context.Context, id domain.ExecutionIdentity) ([]domain.ToolName, error) {
	return view(ctx, s, func(r domain.Reader) ([]domain.ToolName, error) {
		a, tools, err := memberCatalog(r, id, "")
		if err != nil {
			return nil, err
		}
		if _, err := currentMemberAccess(r, a); err != nil {
			return nil, err
		}
		if i := slices.Index(tools, domain.ToolProposeMemory); i >= 0 {
			current, err := s.memoryProposalCurrent(r, a)
			if err != nil {
				return nil, err
			}
			if !current {
				tools = slices.Delete(tools, i, i+1)
			}
		}
		return tools, nil
	})
}

func boundMemberAccess(r domain.Reader, id domain.ExecutionIdentity, tool domain.ToolName) (access, error) {
	a, tools, err := memberCatalog(r, id, tool)
	if err == nil && !slices.Contains(tools, tool) {
		return a, domain.Forbidden
	}
	return a, err
}

func memberCatalog(r domain.Reader, id domain.ExecutionIdentity, tool domain.ToolName) (access, []domain.ToolName, error) {
	a, err := boundAccess(r, id)
	if err != nil {
		return a, nil, err
	}
	a.member, err = r.Member(a.turn.Scope, a.turn.MemberID)
	if err != nil {
		return a, nil, err
	}
	if a.member.Status != domain.MemberActive || (a.member.TaskID != "" && a.member.TaskID != a.wakeup.TaskID) {
		return a, nil, domain.Forbidden
	}
	guest := false
	if a.wakeup.TaskID != "" {
		a.task, err = r.Task(a.turn.Scope, a.wakeup.TaskID)
		if err == nil && queuedDelegateTurn(a.wakeup.Reason) != "" {
			a.trigger, err = turnTrigger(r, a.turn)
		}
	} else {
		a.trigger, err = turnTrigger(r, a.turn)
		if err != nil {
			return a, nil, err
		}
		if a.wakeup.Reason == "work_handback" {
			a.policy, err = policy(r, a.turn.Scope)
		} else if a.wakeup.Reason != independentReply {
			a.discussion = discussionFor(a.wakeup, a.trigger)
			if area := a.trigger.SubareaID; area != "" {
				task, taskErr := r.Task(a.turn.Scope, area)
				if taskErr != nil {
					return a, nil, taskErr
				}
				guest = task.AssigneeMemberID != a.member.ID || isDiscussionWake(a.wakeup.Reason)
				if !guest && a.member.BotID != "" && (tool == "" || tool == domain.ToolProposeMemory) {
					a.policy, err = policy(r, a.turn.Scope)
				}
			} else if !isDiscussionWake(a.wakeup.Reason) {
				a.policy, err = policy(r, a.turn.Scope)
			}
		}
	}
	if err != nil {
		return a, nil, err
	}
	if (tool == "" || tool == domain.ToolLoadSkill) && a.member.BotID != "" && len(a.member.Tools) == 0 &&
		len(a.member.Skills) != 0 && teamCoordinator(a.policy, a.member.ID) {
		a.botSkills, err = r.TurnSkills(a.turn.ID)
		if err != nil {
			return a, nil, err
		}
		a.botSkills = slices.DeleteFunc(a.botSkills, func(skill domain.SkillSnapshot) bool {
			return !skillAllowed(skill, a.member.BotID) || !slices.Contains(a.member.Skills, skill.Name) && !slices.Contains(a.member.Skills, string(skill.ID))
		})
	}
	return a, a.availableTools(guest, len(a.botSkills) != 0), nil
}

func (a *access) availableTools(guest, hasBoundSkills bool) []domain.ToolName {
	tools := []domain.ToolName{domain.ToolReadHistory}
	includeSkillTools := true
	switch {
	case queuedDelegateTurn(a.wakeup.Reason) != "":
		if isDiscussionWake(a.wakeup.Reason) && a.trigger.SourceKind == domain.SourceMember {
			tools = append(tools, domain.ToolSendMessage)
		}
		return grantedTools(a.member, append(tools, domain.ToolReadAttachment))
	case a.wakeup.TaskID != "":
		if a.task.AssigneeMemberID != a.member.ID {
			return grantedTools(a.member, append(tools, domain.ToolHandbackWork))
		}
		tools = append(tools, domain.ToolConfirmWorkInput, domain.ToolDelegateWork, domain.ToolHandbackWork)
	case a.wakeup.Reason == "work_handback":
		tools = append(tools, domain.ToolReadTaskProgress)
		if teamCoordinator(a.policy, a.member.ID) {
			tools = append(tools, domain.ToolCreateMember)
		}
		return grantedTools(a.member, tools)
	case a.wakeup.Reason == independentReply:
		tools = append(tools, domain.ToolReadAttachment, domain.ToolReadTaskProgress, domain.ToolProposeTaskDecision, domain.ToolPublishRunExplanation)
		return grantedTools(a.member, tools)
	case guest:
		return grantedTools(a.member, append(tools, domain.ToolReadAttachment, domain.ToolSendMessage))
	case a.trigger.SubareaID != "":
		tools = append(tools, domain.ToolCoordinateTask)
	case !isDiscussionWake(a.wakeup.Reason) && teamCoordinator(a.policy, a.member.ID):
		includeSkillTools = len(a.member.Tools) != 0
		if a.discussion == publicChat {
			tools = append(tools, domain.ToolCreateMember, domain.ToolCreateTask, domain.ToolChannelTodos, domain.ToolCoordinateTask)
		}
	}
	tools = append(tools, domain.ToolListMembers)
	if a.discussion.canSend() {
		tools = append(tools, domain.ToolSendMessage)
	}
	tools = append(tools, domain.ToolReadAttachment, domain.ToolReadTaskProgress)
	if a.discussion.canAsk() {
		tools = append(tools, domain.ToolProposeTaskDecision)
	}
	if a.discussion == publicChat {
		tools = append(tools, domain.ToolPublishRunExplanation)
		if a.member.BotID != "" && a.member.Lifecycle == domain.Permanent && a.wakeup.Reason == "message" &&
			a.wakeup.TaskID == "" && !a.trigger.Background && localRouteTextInScope(a.turn.Scope, a.trigger) &&
			policyWorkerAllowed(a.policy, a.member.ID) {
			tools = append(tools, domain.ToolProposeMemory)
		}
	}
	if includeSkillTools {
		tools = append(tools, domain.ToolSearchSkills, domain.ToolLoadSkill)
		if a.discussion == publicChat {
			tools = append(tools, domain.ToolCreateSkillDraft)
		}
	} else if a.member.BotID != "" && hasBoundSkills {
		tools = append(tools, domain.ToolLoadSkill)
	}
	return grantedTools(a.member, tools)
}

func grantedTools(member domain.Member, tools []domain.ToolName) []domain.ToolName {
	return slices.DeleteFunc(tools, func(t domain.ToolName) bool {
		return !memberAllowsTool(member, t)
	})
}

func currentMemberAccess(r domain.Reader, a access) (access, error) {
	t := a.turn
	if a.wakeup.Reason == "message" || isDiscussionWake(a.wakeup.Reason) {
		forwarded, err := r.TurnPassedToPeer(t)
		if err != nil {
			return a, err
		}
		if forwarded {
			return a, domain.Problem{Code: domain.PreconditionFailed, Message: "已交给队友，请结束本轮"}
		}
	}
	if t.ReplyMessageID != "" {
		return a, domain.Problem{Code: domain.PreconditionFailed, Message: "讨论发言已送达，本轮无需继续调用工具"}
	}
	if a.wakeup.TaskID != "" {
		var err error
		if a.task.Status != domain.TaskOpen || a.task.Assignment == nil || a.task.Mandate == nil ||
			a.task.Assignment.ID != a.wakeup.AssignmentID || a.task.Assignment.MandateID != a.task.Mandate.ID {
			return a, domain.PreconditionFailed
		}
		a.policy, err = taskAuthority(r, t.Scope, a.task)
		if err != nil {
			return a, err
		}
		if a.task.Assignment.MemberID != a.member.ID {
			d, err := delegatedWake(r, a.wakeup, a.task, a.policy)
			if err != nil {
				return a, err
			}
			a.delegation = &d
			if a.wakeup.AttemptID != "" {
				a.attempt, err = r.TurnAttempt(t.ID)
				if err != nil {
					return a, err
				}
				if a.attempt.ID != a.wakeup.AttemptID || a.attempt.TaskRevision != a.task.Revision || a.attempt.AssignmentID != a.task.Assignment.ID {
					return a, domain.PreconditionFailed
				}
			}
		} else {
			a.attempt, err = r.TurnAttempt(t.ID)
			if err != nil {
				return a, err
			}
			if a.attempt.ID != a.wakeup.AttemptID || a.attempt.TaskRevision != a.task.Revision || a.attempt.AssignmentID != a.task.Assignment.ID {
				return a, domain.PreconditionFailed
			}
		}
	}
	return a, nil
}

func memberIdempotency(id domain.ExecutionIdentity, call domain.MemberCall, key string) domain.IdempotencyRecord {
	return domain.IdempotencyRecord{Operation: "mcp:" + string(call.Name), ActorID: id.MemberID, ScopeID: id.TurnID, Key: key, PayloadSHA256: call.PayloadSHA256}
}

func memberMutation[T any](ctx context.Context, s *Service, id domain.ExecutionIdentity, call domain.MemberCall, key string, fn func(domain.Transaction, *[]domain.Event, access) (T, error)) (T, error) {
	var a access
	return commitMutation(ctx, s, memberIdempotency(id, call, key), func(tx domain.Transaction) error {
		var err error
		a, err = boundMemberAccess(tx, id, call.Name)
		return err
	}, func(tx domain.Transaction, events *[]domain.Event) (T, error) {
		var err error
		a, err = currentMemberAccess(tx, a)
		if err != nil {
			var out T
			return out, err
		}
		return fn(tx, events, a)
	})
}

func toolPage(q domain.ToolPage) domain.PageQuery {
	return domain.PageQuery{Before: q.Before, Limit: q.Limit}
}

func (s *Service) CallMemberTool(ctx context.Context, id domain.ExecutionIdentity, call domain.MemberCall) (any, error) {
	switch call.Name {
	case domain.ToolChannelTodos:
		return s.channelTodoTool(ctx, id, call)
	case domain.ToolProposeMemory:
		return s.proposeMemory(ctx, id, call)
	case domain.ToolListMembers:
		in, ok := call.Input.(domain.ToolPage)
		if !ok {
			return nil, domain.Invalid
		}
		return s.readTool(ctx, id, call.Name, func(r domain.Reader, a access) (any, error) {
			page, err := r.Members(a.turn.Scope, toolPage(in))
			if err != nil {
				return nil, err
			}
			page.Items = slices.DeleteFunc(page.Items, func(m domain.Member) bool { return m.TaskID != "" && m.TaskID != a.task.ID })
			for i, m := range page.Items {
				if m.ID != a.member.ID {
					page.Items[i] = publicMember(m)
				}
			}
			return page, nil
		})
	case domain.ToolReadAttachment:
		in, ok := call.Input.(domain.ToolReadAttachmentInput)
		if !ok {
			return nil, domain.Invalid
		}
		if in.AttachmentID == "" {
			return nil, domain.Problem{Code: domain.Invalid, Message: "参数 attachment_id 不能为空，请指定要读取的附件 ID"}
		}
		if in.Offset < 0 {
			return nil, domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf("参数 offset 不能为负数，当前值为 %d", in.Offset)}
		}
		if in.Length < 0 || in.Length > domain.MaxWorkspaceReadChunkBytes {
			return nil, domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf("参数 length 超出允许范围：当前值为 %d，允许范围为 1 到 %d 字节", in.Length, domain.MaxWorkspaceReadChunkBytes)}
		}
		if strings.HasPrefix(string(in.AttachmentID), artifactPacketPrefix) {
			return s.readArtifactFeedback(ctx, id, in)
		}
		return s.readAttachment(ctx, id, in)
	case domain.ToolReadHistory:
		in, ok := call.Input.(domain.ToolReadHistoryInput)
		if !ok {
			return nil, domain.Invalid
		}
		return s.readTool(ctx, id, call.Name, func(r domain.Reader, a access) (any, error) {
			return r.ChannelHistory(a.turn.Scope, in)
		})
	case domain.ToolReadTaskProgress:
		in, ok := call.Input.(domain.ToolReadTaskProgressInput)
		if !ok {
			return nil, domain.Invalid
		}
		if in.TaskID == "" {
			return nil, domain.Problem{Code: domain.Invalid, Message: "参数 task_id 不能为空，请指定要查询的任务 ID"}
		}
		return s.readTool(ctx, id, call.Name, func(r domain.Reader, a access) (any, error) {
			return readTaskProgress(r, s.cfg.DataDir, a, in)
		})
	case domain.ToolCoordinateTask:
		in, ok := call.Input.(domain.ToolCoordinateTaskInput)
		if !ok {
			return nil, domain.Invalid
		}
		var signals []domain.Turn
		result, err := memberMutation(ctx, s, id, call, in.IdempotencyKey, func(tx domain.Transaction, events *[]domain.Event, a access) (domain.Task, error) {
			return coordinateTask(tx, events, a, in, &signals)
		})
		if err == nil {
			s.signalCancellation(ctx, signals)
		}
		return result, err
	case domain.ToolConfirmWorkInput:
		in, ok := call.Input.(domain.ToolConfirmWorkInputArgs)
		if !ok {
			return nil, domain.Invalid
		}
		return memberMutation(ctx, s, id, call, in.IdempotencyKey, func(tx domain.Transaction, events *[]domain.Event, a access) (domain.TaskWorkInput, error) {
			return confirmWorkInput(tx, events, a, in.WorkInputID)
		})
	case domain.ToolSendMessage:
		in, ok := call.Input.(domain.ToolSendMessageInput)
		if !ok {
			return nil, domain.Invalid
		}
		replied := false
		sent, err := memberMutation(ctx, s, id, call, in.IdempotencyKey, func(tx domain.Transaction, events *[]domain.Event, a access) (domain.MessageResult, error) {
			if in.ForwardQuestion {
				if a.discussion != publicChat || a.delegation != nil {
					return domain.MessageResult{}, domain.Forbidden
				}
				out, err := s.forwardQuestion(tx, events, a, in)
				replied = err == nil
				return out, err
			}
			out, err := s.memberMessage(tx, events, a, in)
			if err != nil {
				return out, err
			}
			if out.Message.Background {
				replied = true
				return out, nil
			}
			replied = a.discussion == openDiscussion || queuedDelegateTurn(a.wakeup.Reason) != "" && len(out.Deliveries) > 0
			if !replied && in.AsReply && a.turn.TaskID == "" && len(out.Deliveries) > 0 && len(out.Deliveries) == len(out.Message.RecipientMemberIDs) {
				more, err := tx.TurnHasAdditionalInput(a.turn.ID)
				if err != nil {
					return out, err
				}
				replied = !more
			}
			if replied {
				a.turn.ReplyMessageID = out.Message.ID
				if err := tx.UpdateTurn(a.turn, a.turn.ClaimToken); err != nil {
					return out, err
				}
			}
			emit(events, domain.EventTurn, a.turn.Scope, a.turn.ID)
			return out, tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: a.turn.Scope, ActorID: a.member.ID, Type: "run_message",
				EntityType: "turn", EntityID: a.turn.ID, Payload: auditPayload(map[string]domain.ID{"message_id": out.Message.ID}), CreatedAt: out.Message.CreatedAt})
		})
		if err == nil && replied {
			s.events.MarkLiveReplySent(id.TurnID)
		}
		return sent, err
	case domain.ToolCreateMember:
		in, ok := call.Input.(domain.ToolCreateMemberInput)
		if !ok {
			return nil, domain.Invalid
		}
		member, err := memberMutation(ctx, s, id, call, in.IdempotencyKey, func(tx domain.Transaction, events *[]domain.Event, a access) (domain.Member, error) {
			m, err := s.toolCreateMember(tx, events, a, in)
			return publicMember(m), err
		})
		if err != nil || member.BotID == "" {
			return member, err
		}
		return s.readTool(ctx, id, call.Name, func(r domain.Reader, a access) (any, error) {
			current, err := r.Member(a.turn.Scope, member.ID)
			if err != nil {
				return nil, err
			}
			if current.BotID != member.BotID || current.Status != domain.MemberActive {
				return nil, domain.PreconditionFailed
			}
			return publicMember(current), nil
		})
	case domain.ToolPublishRunExplanation:
		in, ok := call.Input.(domain.ToolExplanationInput)
		if !ok {
			return nil, domain.Invalid
		}
		return memberMutation(ctx, s, id, call, in.IdempotencyKey, func(tx domain.Transaction, events *[]domain.Event, a access) (domain.RunExplanation, error) {
			if strings.TrimSpace(in.Text) == "" {
				return domain.RunExplanation{}, domain.Problem{Code: domain.Invalid, Message: "参数 text 不能为空，请填写简明公开说明"}
			}
			if len(in.Text) > 1024 {
				return domain.RunExplanation{}, domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf("参数 text 超过 1024 UTF-8 字节上限（当前 %d 字节，%d 字符），请精简说明", len(in.Text), utf8.RuneCountInString(in.Text))}
			}
			out := domain.RunExplanation{TurnID: a.turn.ID, Text: in.Text, CreatedAt: now()}
			emit(events, domain.EventTurn, a.turn.Scope, a.turn.ID)
			return out, tx.InsertExplanation(a.turn.Scope, a.member.ID, in.IdempotencyKey, out)
		})
	case domain.ToolCreateTask:
		in, ok := call.Input.(domain.ToolCreateTaskInput)
		if !ok {
			return nil, domain.Invalid
		}
		return memberMutation(ctx, s, id, call, in.IdempotencyKey, func(tx domain.Transaction, events *[]domain.Event, a access) (domain.MessageResult, error) {
			return s.proposeChatWork(tx, events, a, in)
		})
	case domain.ToolProposeTaskDecision:
		in, ok := call.Input.(domain.ToolProposeDecisionInput)
		if !ok {
			return nil, domain.Invalid
		}
		return memberMutation(ctx, s, id, call, in.IdempotencyKey, func(tx domain.Transaction, events *[]domain.Event, a access) (domain.Decision, error) {
			return proposeDecision(tx, events, a, in)
		})
	case domain.ToolDelegateWork:
		in, ok := call.Input.(domain.ToolDelegateInput)
		if !ok {
			return nil, domain.Invalid
		}
		return memberMutation(ctx, s, id, call, in.IdempotencyKey, func(tx domain.Transaction, events *[]domain.Event, a access) (domain.WorkDelegation, error) {
			if in.TaskID != a.task.ID {
				return domain.WorkDelegation{}, domain.Forbidden
			}
			return s.delegateWork(tx, events, a, a.member.ID, rootBudgetDelegation, in.DelegationInput, "")
		})
	case domain.ToolHandbackWork:
		in, ok := call.Input.(domain.ToolHandbackInput)
		if !ok {
			return nil, domain.Invalid
		}
		return memberMutation(ctx, s, id, call, in.IdempotencyKey, func(tx domain.Transaction, events *[]domain.Event, a access) (domain.WorkReport, error) {
			if in.TaskID != a.task.ID {
				return domain.WorkReport{}, domain.Forbidden
			}
			return s.handbackWork(tx, events, a, a.member.ID, in.DelegationID, in.HandbackInput)
		})
	case domain.ToolSearchSkills:
		in, ok := call.Input.(domain.ToolSearchSkillsInput)
		if !ok {
			return nil, domain.Invalid
		}
		return s.readTool(ctx, id, call.Name, func(r domain.Reader, a access) (any, error) {
			page, err := r.AvailableSkills(a.turn.Scope, in.Query, toolPage(in.ToolPage))
			page.Items = slices.DeleteFunc(page.Items, func(skill domain.SkillSnapshot) bool {
				return !skillAllowed(skill, a.member.BotID)
			})
			for i := range page.Items {
				page.Items[i].Access = nil
				page.Items[i].Content = ""
			}
			return page, err
		})
	case domain.ToolLoadSkill:
		in, ok := call.Input.(domain.ToolLoadSkillInput)
		if !ok || in.SnapshotID == "" {
			return nil, domain.Invalid
		}
		var record domain.SkillSnapshot
		err := s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
			a, err := memberAccess(tx, id, call.Name)
			if err != nil {
				return err
			}
			pinned := a.botSkills
			if len(pinned) == 0 {
				pinned, err = tx.TurnSkills(a.turn.ID)
				if err != nil {
					return err
				}
			}
			for _, r := range pinned {
				if r.ID == in.SnapshotID {
					if !skillAllowed(r, a.member.BotID) {
						return domain.Forbidden
					}
					record = r
					return nil
				}
			}
			record, err = tx.Skill(a.turn.Scope, in.SnapshotID)
			if err != nil {
				return err
			}
			if !skillAllowed(record, a.member.BotID) {
				return domain.Forbidden
			}
			for _, r := range pinned {
				if r.Name == record.Name && r.SourceURI == record.SourceURI {
					return domain.Conflict
				}
			}
			if len(a.botSkills) != 0 {
				return domain.Forbidden
			}
			if err := tx.BindSkill(a.turn.ID, record.ID, now()); err != nil {
				return err
			}
			emit(events, domain.EventTurn, a.turn.Scope, a.turn.ID)
			return nil
		})
		if err != nil {
			return nil, err
		}
		record.Access = nil
		return s.loadArchive(record, in.Resource)
	case domain.ToolCreateSkillDraft:
		in, ok := call.Input.(domain.ToolCreateSkillDraftInput)
		if !ok {
			return nil, domain.Invalid
		}
		return s.toolCreateSkillDraft(ctx, id, call, in)
	default:
		return nil, domain.Invalid
	}
}

func (s *Service) readTool(ctx context.Context, id domain.ExecutionIdentity, name domain.ToolName, fn func(domain.Reader, access) (any, error)) (any, error) {
	return view(ctx, s, func(r domain.Reader) (any, error) {
		a, err := memberAccess(r, id, name)
		if err != nil {
			return nil, err
		}
		return fn(r, a)
	})
}

func proposeDecision(tx domain.Transaction, events *[]domain.Event, a access, in domain.ToolProposeDecisionInput) (domain.Decision, error) {
	var d domain.Decision
	if strings.TrimSpace(in.Question) == "" {
		return d, domain.Problem{Code: domain.Invalid, Message: "参数 question 不能为空，请填写需要用户决策的问题说明"}
	}
	if len(in.Items) != 0 {
		if len(in.Options) != 0 || in.Recommended != nil {
			return d, domain.Problem{Code: domain.Invalid, Message: "使用参数 items 提多题决策时，必须省略顶层 options 和 recommended"}
		}
		if a.task.ID == "" && in.TaskID != "" {
			return d, domain.Problem{Code: domain.Invalid, Message: "非任务执行轮次中使用 items 提决策时，不能指定 task_id"}
		}
		if total := len(in.Question) + len(auditPayload(in.Items)); total > maxChatMessageBytes {
			return d, domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf("参数 question 与 items 合计超过 %d UTF-8 字节上限（当前 %d 字节），请精简问题和选项", maxChatMessageBytes, total)}
		}
		if err := validateQuestionItems(in.Items); err != nil {
			return d, err
		}
	}
	if in.Recommended != nil && (*in.Recommended < 0 || *in.Recommended >= len(in.Options)) {
		if len(in.Options) == 0 {
			return d, domain.Problem{Code: domain.Invalid, Message: "未提供顶层 options 时不能传入参数 recommended"}
		}
		return d, domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf("参数 recommended=%d 超出 options 索引范围（共 %d 项，允许 0 到 %d）", *in.Recommended, len(in.Options), len(in.Options)-1)}
	}
	if a.delegation != nil || in.TaskID != a.task.ID {
		return d, domain.Forbidden
	}
	p, err := policy(tx, a.turn.Scope)
	if err != nil {
		return d, err
	}
	d = domain.Decision{ID: newID(), Scope: a.turn.Scope, TaskID: a.task.ID, TaskRevision: a.task.Revision, OwnerMemberID: a.member.ID, Kind: domain.GeneralDecision,
		Relay: "origin_channel", Status: domain.DecisionOpen, AuthorMemberID: a.member.ID, AuthorTurnID: a.turn.ID, Version: 1, CreatedAt: now(),
		Question: domain.DecisionQuestion{Text: strings.TrimSpace(in.Question), Facts: strings.TrimSpace(in.Facts), Options: in.Options, Recommended: in.Recommended, PolicyRevision: p.Revision}}
	if len(in.Items) != 0 {
		d.Question.Items = in.Items
	}
	if len(d.Question.Options) == 0 {
		d.Question.Options = nil
	}
	if a.task.ID != "" {
		d.Relay, d.AssignmentID, d.MandateID, d.AuthorityGeneration = "task_owner", a.task.Assignment.ID, a.task.Mandate.ID, a.task.Mandate.AuthorityGeneration
	}
	d.SubareaID, err = turnSubarea(tx, a.turn)
	if err != nil {
		return d, err
	}
	return saveProposedDecision(tx, events, d)
}

func (s *Service) memberMessage(tx domain.Transaction, events *[]domain.Event, a access, in domain.ToolSendMessageInput) (domain.MessageResult, error) {
	if a.delegation != nil {
		if queuedDelegateTurn(a.wakeup.Reason) == "" || !isDiscussionWake(a.wakeup.Reason) {
			return domain.MessageResult{}, domain.Forbidden
		}
		trigger := a.trigger
		if trigger.SourceKind != domain.SourceMember || len(in.RecipientMemberIDs) != 1 || in.RecipientMemberIDs[0] != trigger.SenderID ||
			in.ReplyToMessageID != "" && in.ReplyToMessageID != trigger.ID {
			return domain.MessageResult{}, domain.Problem{Code: domain.Forbidden, Message: "本轮只能答复原任务消息的发起人"}
		}
		in.ReplyToMessageID = trigger.ID
	}
	if isDiscussionWake(a.wakeup.Reason) {
		if err := checkDiscussionWake(tx, a.wakeup); err != nil {
			return domain.MessageResult{}, err
		}
	}
	if a.discussion != publicChat {
		in.Content = discussionBody(in.Content)
	}
	if strings.TrimSpace(in.Content) == "" {
		return domain.MessageResult{}, domain.Problem{Code: domain.Invalid, Message: "参数 content 不能为空，请填写消息正文（如需静默转交原问题，请将 forward_question 设为 true）"}
	}
	recipients := discussionRecipients(in.RecipientMemberIDs)
	switch a.discussion {
	case summarizeDiscussion:
		return domain.MessageResult{}, domain.Problem{Code: domain.PreconditionFailed, Message: "请直接回复讨论结论"}
	case privateDiscussion, reviewOpinion:
		if in.ReplyToMessageID != "" && in.ReplyToMessageID != a.trigger.ID {
			return domain.MessageResult{}, domain.Problem{Code: domain.Invalid, Message: "当前私下讨论轮次中参数 reply_to_message_id 只能留空或指向本轮触发消息"}
		}
		return s.relayOpinion(tx, events, a.turn, a.trigger, in.Content, recipients)
	}
	if in.ReplyToMessageID == "" && a.discussion == openDiscussion {
		quote, err := discussionReplySource(tx, a.turn, a.trigger.ID)
		if err != nil {
			return domain.MessageResult{}, err
		}
		in.ReplyToMessageID = quote
	} else if in.ReplyToMessageID == "" && a.task.ID == "" && in.AsReply && len(recipients) > 0 {
		in.ReplyToMessageID = a.trigger.ID
	} else if in.ReplyToMessageID == "" && a.task.ID == "" && (len(recipients) > 0 || isDiscussionWake(a.wakeup.Reason)) {
		root, err := tx.RootBudgetActivity(a.turn.Scope, a.turn.DeliveryID)
		if err != nil {
			return domain.MessageResult{}, err
		}
		in.ReplyToMessageID = root.RootMessageID
	}
	if err := requireTaskHistoryMessage(tx, a.turn.Scope, a.task.ID, in.ReplyToMessageID); err != nil {
		return domain.MessageResult{}, err
	}
	subarea, err := turnSubarea(tx, a.turn)
	if err != nil {
		return domain.MessageResult{}, err
	}
	sent, err := sendMessage(tx, events, a.turn.Scope, domain.MessageInput{SubareaID: subarea, Content: in.Content, ReplyToMessageID: in.ReplyToMessageID,
		RecipientMemberIDs: recipients, TaskID: a.task.ID}, a.member.ID, domain.SourceMember)
	if err != nil {
		return sent, err
	}
	if len(recipients) != 0 || a.discussion == openDiscussion && isDiscussionWake(a.wakeup.Reason) {
		err := s.routeDiscussionTurn(tx, events, a.turn, &sent, recipients)
		return sent, err
	}
	return sent, err
}

func requireTaskHistoryMessage(r domain.Reader, scope domain.Scope, task, message domain.ID) error {
	if task == "" || message == "" {
		return nil
	}
	page, err := r.TaskHistory(scope, task, domain.HistoryQuery{MessageID: message})
	if err != nil {
		return err
	}
	if len(page.Items) != 1 || page.Items[0].ID != message {
		return domain.NotFound
	}
	return nil
}

func (s *Service) proposeChatWork(tx domain.Transaction, events *[]domain.Event, a access, in domain.ToolCreateTaskInput) (domain.MessageResult, error) {
	var out domain.MessageResult
	if a.wakeup.TaskID != "" || !toolActive(a.turn) || a.turn.AcceptedAt == nil {
		return out, domain.Forbidden
	}
	if strings.TrimSpace(in.Title) == "" {
		return out, domain.Problem{Code: domain.Invalid, Message: "参数 title 不能为空，请填写简洁的任务与子区标题"}
	}
	if in.RequirementMessageID != "" && in.RequirementQuote == "" {
		return out, domain.Problem{Code: domain.Invalid, Message: "提供参数 requirement_message_id 时必须同时提供 requirement_quote（逐字摘录用户补充要求）"}
	}
	wakeups, err := tx.TurnWakeups(a.turn.ID)
	if err != nil {
		return out, err
	}
	var source domain.Message
	for _, wake := range wakeups {
		delivery, err := tx.Delivery(a.turn.Scope, wake.DeliveryID)
		if err != nil {
			return out, err
		}
		if in.SourceMessageID != "" && delivery.MessageID != in.SourceMessageID {
			continue
		}
		source, err = tx.Message(a.turn.Scope, delivery.MessageID)
		if err != nil {
			return out, err
		}
		if localRouteTextInScope(a.turn.Scope, source) {
			break
		}
		source = domain.Message{}
	}
	if source.ID == "" || source.WorkHold || source.TaskID != "" || isProgressOnly(source.Content) {
		return out, domain.Forbidden
	}
	out.Message = source
	if routed, found, err := messageRouteProposal(tx, source); err != nil {
		return out, err
	} else if found && (routed.TaskID != "" || routed.Intent == routeproposal.DiscussOnly) {
		return out, domain.Forbidden
	}

	proposal := routeproposal.Proposal{Intent: routeproposal.NewWork, GoalSummary: in.Title, ObjectiveMessageID: in.ObjectiveMessageID}
	if in.RequirementQuote != "" {
		proposal.Requirement = &routeproposal.SupplementalRequirement{MessageID: in.RequirementMessageID, Quote: in.RequirementQuote}
	}
	owner := a.member.ID
	if in.AssigneeMemberID != "" {
		owner = in.AssigneeMemberID
		if member, err := tx.Member(source.Scope, owner); err != nil || member.Status != domain.MemberActive || member.TaskID != "" {
			return out, domain.Forbidden
		}
		source.RecipientMemberIDs = []domain.ID{owner}
	}
	var handoff *domain.Message
	if progress := strings.TrimSpace(in.Handoff); progress != "" || len(in.HandoffFiles) > 0 {
		if progress == "" {
			return out, domain.Problem{Code: domain.Invalid, Message: "提供参数 handoff_files 时必须同时提供非空的 handoff 交接说明"}
		}
		if len(progress) > 4096 {
			return out, domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf("参数 handoff 超过 4096 UTF-8 字节上限（当前 %d 字节，%d 字符），请精简交接说明", len(progress), utf8.RuneCountInString(progress))}
		}
		if len(in.HandoffFiles) > 16 {
			return out, domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf("参数 handoff_files 最多包含 16 个文件（当前 %d 个），请只保留最相关文件", len(in.HandoffFiles))}
		}
		handoff = &domain.Message{SenderID: a.member.ID, SourceKind: domain.SourceMember, Content: "主频道交接：" + progress}
		for _, path := range in.HandoffFiles {
			handoff.References = append(handoff.References, domain.MessageReference{Kind: "file", CopyID: source.ProjectID, Path: path})
		}
	}
	if handoff == nil && owner != a.member.ID {
		handoff = &domain.Message{SenderID: a.member.ID, SourceKind: domain.SourceMember, Content: "主频道交接：" + textExcerpt(strings.TrimSpace(in.Title), 4096)}
	}
	out.Decision, out.Task, err = admitChatProposal(tx, events, source, []domain.ID{owner}, proposal, handoff)
	if err == nil && in.AssigneeMemberID != "" && out.Task != nil && out.Task.AssigneeMemberID != owner {
		out.Delegation, err = s.splitChatWork(tx, events, a, source, *out.Task, in)
		if err == nil && out.Delegation != nil && out.Delegation.Status == "budget_exhausted" && out.Delegation.DelegateMemberID != "" {
			out.DeliveryOutcomes = []domain.RecipientDeliveryOutcome{{
				RecipientMemberID: out.Delegation.DelegateMemberID,
				Status:            domain.DeliveryOutcomeBudgetExhausted,
				Reason:            out.Delegation.Notice,
			}}
			out.DeliveryNotice = summarizeDeliveryNotice(out.DeliveryOutcomes)
		}
	} else if err == nil && len(in.DependsOn) != 0 {
		return domain.MessageResult{}, domain.Problem{Code: domain.Invalid, Message: "参数 depends_on 仅用于同一任务的后续分工，请先指定负责人，再为其他成员设置依赖"}
	}
	return out, err
}

func auditPayload(v any) json.RawMessage {
	encoded, _ := json.Marshal(v)
	return encoded
}
