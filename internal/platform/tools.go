package platform

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/scheduler"
)

type access struct {
	turn       domain.Turn
	wakeup     domain.Wakeup
	member     domain.Member
	task       domain.TaskDetails
	policy     domain.Policy
	attempt    domain.Attempt
	delegation *domain.WorkDelegation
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
	return s.authenticateExecution(ctx, token, false)
}

func (s *Service) AuthenticateVerifier(ctx context.Context, token string) (domain.ExecutionIdentity, error) {
	return s.authenticateExecution(ctx, token, true)
}

func (s *Service) authenticateExecution(ctx context.Context, token string, verifier bool) (domain.ExecutionIdentity, error) {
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
				if strings.HasPrefix(w.Reason, verifierPrefix) != verifier {
					return domain.ExecutionIdentity{}, domain.Unauthorized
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

func requiresExplicitToolGrant(tool domain.ToolName) bool {
	return tool == domain.ToolRecordExperience || tool == domain.ToolCreateSkillDraft
}

func memberAllowsTool(member domain.Member, tool domain.ToolName) bool {
	if len(member.Tools) == 0 {
		return !requiresExplicitToolGrant(tool)
	}
	return slices.Contains(member.Tools, tool)
}

func memberAccess(r domain.Reader, id domain.ExecutionIdentity, tool domain.ToolName, write bool) (access, error) {
	a, err := boundMemberAccess(r, id, tool)
	if err != nil {
		return a, err
	}
	return currentMemberAccess(r, a, tool, write)
}

func boundMemberAccess(r domain.Reader, id domain.ExecutionIdentity, tool domain.ToolName) (access, error) {
	a, err := boundAccess(r, id)
	if err != nil {
		return a, err
	}
	if strings.HasPrefix(a.wakeup.Reason, verifierPrefix) {
		return a, domain.Unauthorized
	}
	t := a.turn
	a.member, err = r.Member(t.Scope, t.MemberID)
	if err != nil {
		return a, err
	}
	if a.member.Status != domain.MemberActive ||
		(a.member.TaskID != "" && a.member.TaskID != a.wakeup.TaskID) ||
		!memberAllowsTool(a.member, tool) {
		return a, domain.Forbidden
	}
	return a, nil
}

func currentMemberAccess(r domain.Reader, a access, tool domain.ToolName, write bool) (access, error) {
	t := a.turn
	if a.wakeup.TaskID != "" {
		var err error
		a.task, err = r.Task(t.Scope, a.wakeup.TaskID)
		if err != nil {
			return a, err
		}
		if (a.task.Status != domain.TaskOpen && a.task.Status != domain.TaskSubmitted) || a.task.Assignment == nil || a.task.Mandate == nil ||
			a.task.Assignment.ID != a.wakeup.AssignmentID || a.task.Assignment.MandateID != a.task.Mandate.ID {
			return a, domain.PreconditionFailed
		}
		a.policy, err = taskAuthority(r, t.Scope, a.task)
		if err != nil {
			return a, err
		}
		if a.task.Assignment.MemberID != a.member.ID {
			switch tool {
			case domain.ToolHandbackWork, domain.ToolReadArtifact, domain.ToolPublishArtifact, domain.ToolListWorkspaceDirectory,
				domain.ToolDelegateWork, domain.ToolEditWorkspaceFile, domain.ToolDeleteWorkspaceFile, domain.ToolRenameWorkspaceFile:
			default:
				return a, domain.Forbidden
			}
			d, err := delegatedWake(r, a.wakeup, a.task, a.policy)
			if err != nil {
				return a, err
			}
			switch tool {
			case domain.ToolEditWorkspaceFile, domain.ToolDeleteWorkspaceFile, domain.ToolRenameWorkspaceFile:
				if d.DirectoryWrite == nil {
					return a, domain.Forbidden
				}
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
	if write {
		ops, err := r.Operations(t.ID)
		if err != nil {
			return a, err
		}
		for _, op := range ops {
			if scheduler.PendingWrite(op.Outcome) {
				return a, domain.PreconditionRequired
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
		a, err = currentMemberAccess(tx, a, call.Name, true)
		if err != nil {
			var out T
			return out, err
		}
		return fn(tx, events, a)
	})
}

func (s *Service) toolSubmit(ctx context.Context, id domain.ExecutionIdentity, call domain.MemberCall, in domain.ToolSubmitInput) (domain.Submission, error) {
	var out domain.Submission
	var a access
	record := memberIdempotency(id, call, in.IdempotencyKey)
	if !validIdempotency(record) {
		return out, domain.Invalid
	}
	prior, err := view(ctx, s, func(r domain.Reader) (*domain.IdempotencyRecord, error) {
		bound, err := boundMemberAccess(r, id, call.Name)
		if err != nil {
			return nil, err
		}
		taskID := bound.wakeup.TaskID
		if taskID == "" || (in.TaskAssertion != nil && *in.TaskAssertion != taskID) {
			return nil, domain.Forbidden
		}
		payload := in
		payload.TaskAssertion = &taskID
		body, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		digest := sha256.Sum256(body)
		call.PayloadSHA256 = hex.EncodeToString(digest[:])
		record.PayloadSHA256 = call.PayloadSHA256
		if prior, err := r.Idempotency(record); err != nil || prior != nil {
			return prior, err
		}
		a, err = currentMemberAccess(r, bound, call.Name, true)
		return nil, err
	})
	if err != nil {
		return out, err
	}
	if prior != nil {
		err = json.Unmarshal(prior.Result, &out)
		return out, err
	}
	taskID, attemptID := a.task.ID, a.attempt.ID
	if taskID == "" || attemptID == "" {
		return out, domain.Forbidden
	}
	if a.attempt.Worktree != nil {
		volume, err := view(ctx, s, func(r domain.Reader) (*domain.WorktreeVolumeRecord, error) {
			return readWorktreeVolume(r, a.turn, a.attempt.ID)
		})
		if err != nil {
			return out, err
		}
		if volume != nil {
			return memberMutation(ctx, s, id, call, in.IdempotencyKey, func(tx domain.Transaction, _ *[]domain.Event, a access) (domain.Submission, error) {
				return queueWorktreeVolumeSubmission(tx, a, in)
			})
		}
	}
	seal, unlock, err := s.submissionWorktreeSeal(ctx, a.turn.ProjectID, taskID, attemptID)
	if err != nil {
		return out, err
	}
	defer unlock()
	return memberMutation(ctx, s, id, call, in.IdempotencyKey, func(tx domain.Transaction, events *[]domain.Event, a access) (domain.Submission, error) {
		if a.task.ID != taskID || a.attempt.ID != attemptID {
			return domain.Submission{}, domain.Forbidden
		}
		input := domain.SubmissionInput{AttemptID: a.attempt.ID, Summary: in.Summary, Artifacts: in.Artifacts}
		return submit(tx, events, a.turn.Scope, a.task.ID, input, a.member.ID, seal)
	})
}

func toolPage(q domain.ToolPage) domain.PageQuery {
	return domain.PageQuery{Before: q.Before, Limit: q.Limit}
}

func (s *Service) CallMemberTool(ctx context.Context, id domain.ExecutionIdentity, call domain.MemberCall) (any, error) {
	switch call.Name {
	case domain.ToolListMembers:
		in, ok := call.Input.(domain.ToolPage)
		if !ok {
			return nil, domain.Invalid
		}
		return s.readTool(ctx, id, call.Name, func(r domain.Reader, a access) (any, error) {
			page, err := r.Members(a.turn.Scope, toolPage(in))
			page.Items = slices.DeleteFunc(page.Items, func(m domain.Member) bool { return m.TaskID != "" && m.TaskID != a.task.ID })
			for i := range page.Items {
				page.Items[i].Workspace = ""
			}
			return page, err
		})
	case domain.ToolReadChannel:
		in, ok := call.Input.(domain.ToolPage)
		if !ok {
			return nil, domain.Invalid
		}
		return s.readTool(ctx, id, call.Name, func(r domain.Reader, a access) (any, error) {
			return memberHistory(r, a, domain.HistoryQuery{PageQuery: toolPage(in)})
		})
	case domain.ToolReadHistory:
		in, ok := call.Input.(domain.ToolReadHistoryInput)
		if !ok {
			return nil, domain.Invalid
		}
		return s.readTool(ctx, id, call.Name, func(r domain.Reader, a access) (any, error) {
			return memberHistory(r, a, domain.HistoryQuery{PageQuery: toolPage(in.ToolPage), MessageID: in.MessageID})
		})
	case domain.ToolSearchHistory:
		in, ok := call.Input.(domain.ToolSearchHistoryInput)
		if !ok || strings.TrimSpace(in.Query) == "" {
			return nil, domain.Invalid
		}
		return s.readTool(ctx, id, call.Name, func(r domain.Reader, a access) (any, error) {
			return memberHistory(r, a, domain.HistoryQuery{PageQuery: toolPage(in.ToolPage), Text: in.Query})
		})
	case domain.ToolReadTaskProgress:
		in, ok := call.Input.(domain.ToolReadTaskProgressInput)
		if !ok || in.TaskID == "" {
			return nil, domain.Invalid
		}
		return s.readTool(ctx, id, call.Name, func(r domain.Reader, a access) (any, error) {
			return readTaskProgress(r, a, in.TaskID)
		})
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
		return memberMutation(ctx, s, id, call, in.IdempotencyKey, func(tx domain.Transaction, events *[]domain.Event, a access) (domain.MessageResult, error) {
			out, err := s.memberMessage(tx, events, a, in)
			if err != nil {
				return out, err
			}
			emit(events, domain.EventTurn, a.turn.Scope, a.turn.ID)
			return out, tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: a.turn.Scope, ActorID: a.member.ID, Type: "run_message",
				EntityType: "turn", EntityID: a.turn.ID, Payload: auditPayload(map[string]domain.ID{"message_id": out.Message.ID}), CreatedAt: out.Message.CreatedAt})
		})
	case domain.ToolCreateMember:
		in, ok := call.Input.(domain.ToolCreateMemberInput)
		if !ok {
			return nil, domain.Invalid
		}
		return memberMutation(ctx, s, id, call, in.IdempotencyKey, func(tx domain.Transaction, events *[]domain.Event, a access) (domain.Member, error) {
			return s.toolCreateMember(tx, events, a, in)
		})
	case domain.ToolPublishRunExplanation:
		in, ok := call.Input.(domain.ToolExplanationInput)
		if !ok {
			return nil, domain.Invalid
		}
		return memberMutation(ctx, s, id, call, in.IdempotencyKey, func(tx domain.Transaction, events *[]domain.Event, a access) (domain.RunExplanation, error) {
			if strings.TrimSpace(in.Text) == "" {
				return domain.RunExplanation{}, domain.Invalid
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
		if id.TaskID != "" {
			return memberMutation(ctx, s, id, call, in.IdempotencyKey, func(tx domain.Transaction, events *[]domain.Event, a access) (domain.Task, error) {
				input := domain.TaskInput{Title: in.Title, Description: in.Description, Acceptance: in.Acceptance}
				return splitTask(tx, events, a, input)
			})
		}
		return memberMutation(ctx, s, id, call, in.IdempotencyKey, func(tx domain.Transaction, events *[]domain.Event, a access) (domain.MessageResult, error) {
			return proposeChatWork(tx, events, a, in)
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
			return s.delegateWork(tx, events, a, a.member.ID, in.DelegationInput)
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
			return handbackWork(tx, events, a, a.member.ID, in.DelegationID, in.HandbackInput)
		})
	case domain.ToolSubmitResult:
		in, ok := call.Input.(domain.ToolSubmitInput)
		if !ok {
			return nil, domain.Invalid
		}
		return s.toolSubmit(ctx, id, call, in)
	case domain.ToolPublishArtifact:
		in, ok := call.Input.(domain.ToolPublishInput)
		if !ok {
			return nil, domain.Invalid
		}
		return s.toolPublish(ctx, id, call, in)
	case domain.ToolEditWorkspaceFile:
		in, ok := call.Input.(domain.ToolEditWorkspaceFileInput)
		if !ok {
			return nil, domain.Invalid
		}
		return s.toolEditWorkspaceFile(ctx, id, call, in)
	case domain.ToolDeleteWorkspaceFile:
		in, ok := call.Input.(domain.ToolDeleteWorkspaceFileInput)
		if !ok {
			return nil, domain.Invalid
		}
		return s.mutateWorkspaceFilePath(ctx, id, call, in, "")
	case domain.ToolRenameWorkspaceFile:
		in, ok := call.Input.(domain.ToolRenameWorkspaceFileInput)
		if !ok || in.Destination == "" {
			return nil, domain.Invalid
		}
		return s.mutateWorkspaceFilePath(ctx, id, call, domain.ToolDeleteWorkspaceFileInput{
			ToolWrite: in.ToolWrite, WriteGrantID: in.WriteGrantID, Path: in.Path, Revision: in.Revision,
		}, in.Destination)
	case domain.ToolReadArtifact:
		in, ok := call.Input.(domain.ToolReadArtifactInput)
		if !ok {
			return nil, domain.Invalid
		}
		if in.Path != "" {
			if in.ArtifactID != "" || in.VersionID != "" {
				return nil, domain.Invalid
			}
			return s.toolWorkspaceRead(ctx, id, in)
		}
		if in.Offset != nil || in.Length != 0 || in.Encoding != "" || in.Revision != "" {
			return nil, domain.Invalid
		}
		return s.toolReadArtifact(ctx, id, in, call.DeferReceipt)
	case domain.ToolListWorkspaceDirectory:
		in, ok := call.Input.(domain.ToolListWorkspaceDirectoryInput)
		if !ok {
			return nil, domain.Invalid
		}
		return s.toolWorkspaceList(ctx, id, in)
	case domain.ToolSearchSkills:
		in, ok := call.Input.(domain.ToolSearchSkillsInput)
		if !ok {
			return nil, domain.Invalid
		}
		return s.readTool(ctx, id, call.Name, func(r domain.Reader, a access) (any, error) {
			page, err := r.Skills(a.turn.Scope, in.Query, toolPage(in.ToolPage))
			for i := range page.Items {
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
			a, err := memberAccess(tx, id, call.Name, false)
			if err != nil {
				return err
			}
			pinned, err := tx.TurnSkills(a.turn.ID)
			if err != nil {
				return err
			}
			for _, r := range pinned {
				if r.ID == in.SnapshotID {
					record = r
					return nil
				}
			}
			record, err = tx.Skill(a.turn.Scope, in.SnapshotID)
			if err != nil {
				return err
			}
			for _, r := range pinned {
				if r.Name == record.Name && r.SourceURI == record.SourceURI {
					return domain.Conflict
				}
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
		return s.loadArchive(record, in.Resource)
	case domain.ToolSearchExperiences:
		in, ok := call.Input.(domain.ToolSearchExperiencesInput)
		if !ok || len(in.Query) > 2048 {
			return nil, domain.Invalid
		}
		return s.readTool(ctx, id, call.Name, func(r domain.Reader, a access) (any, error) {
			return memberExperiences(r, a, in.Query, toolPage(in.ToolPage))
		})
	case domain.ToolRecordExperience:
		in, ok := call.Input.(domain.ToolRecordExperienceInput)
		if !ok {
			return nil, domain.Invalid
		}
		return memberMutation(ctx, s, id, call, in.IdempotencyKey, func(tx domain.Transaction, events *[]domain.Event, a access) (domain.ToolRecordExperienceResult, error) {
			return recordMemberExperience(tx, events, a, in)
		})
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
		a, err := memberAccess(r, id, name, false)
		if err != nil {
			return nil, err
		}
		return fn(r, a)
	})
}

func proposeDecision(tx domain.Transaction, events *[]domain.Event, a access, in domain.ToolProposeDecisionInput) (domain.Decision, error) {
	var d domain.Decision
	if strings.TrimSpace(in.Question) == "" || (in.Recommended != nil && (*in.Recommended < 0 || *in.Recommended >= len(in.Options))) {
		return d, domain.Invalid
	}
	if a.delegation != nil || (a.task.ID != "" && in.TaskID != a.task.ID) {
		return d, domain.Forbidden
	}
	var draft *domain.TaskDetails
	if a.task.ID == "" && in.TaskID != "" {
		t, err := tx.Task(a.turn.Scope, in.TaskID)
		if err != nil {
			return d, err
		}
		if t.Mandate != nil || t.Assignment != nil || t.Status != domain.TaskOpen {
			return d, domain.Forbidden
		}
		draft = &t
	}
	p, err := policy(tx, a.turn.Scope)
	if err != nil {
		return d, err
	}
	d = domain.Decision{ID: newID(), Scope: a.turn.Scope, TaskID: a.task.ID, TaskRevision: a.task.Revision, OwnerMemberID: a.member.ID, Kind: domain.GeneralDecision,
		Relay: "origin_channel", Status: domain.DecisionOpen, AuthorMemberID: a.member.ID, AuthorTurnID: a.turn.ID, Version: 1, CreatedAt: now(),
		Question: domain.DecisionQuestion{Text: strings.TrimSpace(in.Question), Facts: strings.TrimSpace(in.Facts), Options: in.Options, Recommended: in.Recommended, PolicyRevision: p.Revision}}
	if len(d.Question.Options) == 0 {
		d.Question.Options = nil
	}
	if a.task.ID != "" {
		d.Relay, d.AssignmentID, d.MandateID, d.AuthorityGeneration = "task_owner", a.task.Assignment.ID, a.task.Mandate.ID, a.task.Mandate.AuthorityGeneration
	}
	if draft == nil && in.PolicyOperation != "" {
		return d, domain.Invalid
	}
	if draft != nil {
		d.Kind, d.TaskID, d.TaskRevision = domain.AuthorizationDecision, draft.ID, draft.Revision
		d.Question.Action, d.Question.RequestedTask = domain.AuthorizeWork, &draft.TaskInput
		d.Question.Options = []domain.DecisionOption{{Label: "授权本次", Effect: "authorize", MemberID: a.member.ID}, {Label: "继续讨论", Effect: "dismiss"}}
		op := in.PolicyOperation
		if op == "" {
			op = domain.TextWork
			if draft.WorkspaceWrite {
				op = domain.WorkspaceWrite
			}
		}
		if (op != domain.TextWork && op != domain.ReadOnlyInvestigation && op != domain.WorkspaceWrite) ||
			(op == domain.WorkspaceWrite) != draft.WorkspaceWrite {
			return d, domain.Invalid
		}
		if op != domain.TextWork {
			directoryBlock, err := channelDirectoryRestriction(tx, d.Scope, op == domain.WorkspaceWrite)
			if err != nil {
				return d, err
			}
			d.Question.PolicyOperation = op
			d.Question.Text, d.Question.Options, err = authorizationOptions(tx, d.Scope, op, []domain.Member{a.member}, op == domain.WorkspaceWrite, directoryBlock, nil)
			if err != nil {
				return d, err
			}
		}
		d.Question.Recommended = nil
	}
	return saveProposedDecision(tx, events, d)
}

func (s *Service) toolCreateMember(tx domain.Transaction, events *[]domain.Event, a access, in domain.ToolCreateMemberInput) (domain.Member, error) {
	var out domain.Member
	p, err := policy(tx, a.turn.Scope)
	if err != nil {
		return out, err
	}
	if !p.Enabled || !p.AllowZeroMemberCreate || p.CoordinatorMemberID != a.member.ID || in.TaskID != a.task.ID ||
		(in.TaskID != "" && a.attempt.ID == "") {
		return out, domain.Forbidden
	}
	count := 0
	ch := domain.Scope{ProjectID: a.turn.ProjectID, ChannelID: a.turn.ChannelID}
	for q := (domain.PageQuery{Limit: 100}); ; {
		page, err := tx.Members(ch, q)
		if err != nil {
			return out, err
		}
		count += len(page.Items)
		if count >= p.MaxMembers {
			return out, domain.Conflict
		}
		if page.NextCursor == "" {
			break
		}
		q.Before = page.NextCursor
	}
	member := domain.MemberInput{Name: in.Name, Role: in.Role, ProfileID: in.ProfileID, Lifecycle: domain.Temporary, TaskID: in.TaskID}
	if in.ProfileID != "" {
		profile, err := tx.Profile(in.ProfileID)
		if err != nil {
			return out, err
		}
		if profile.ArchivedAt != nil || len(profile.PermissionRequirements) != 0 {
			return out, domain.Forbidden
		}
		if err := fillProfile(&member, profile); err != nil {
			return out, err
		}
	} else {
		member.ProviderID, member.Model = p.DefaultProviderID, p.DefaultModel
	}
	node, err := s.projectExecutionNode(tx, a.turn.ProjectID)
	if err != nil {
		return out, err
	}
	if !readyProvider(s.nodeProviderStatus(node, member.ProviderID)) {
		return out, domain.Unavailable
	}
	delivery, err := tx.Delivery(a.turn.Scope, a.turn.DeliveryID)
	if err != nil {
		return out, err
	}
	out, err = saveMember(tx, a.turn.Scope, "", a.member.ID, member, delivery.MessageID, domain.CreatedJoin)
	emit(events, domain.EventMember, a.turn.Scope, out.ID)
	return out, err
}

func (s *Service) memberMessage(tx domain.Transaction, events *[]domain.Event, a access, in domain.ToolSendMessageInput) (domain.MessageResult, error) {
	if strings.TrimSpace(in.Content) == "" {
		return domain.MessageResult{}, domain.Invalid
	}
	recipients := discussionRecipients(in.RecipientMemberIDs)
	if a.delegation != nil {
		return domain.MessageResult{}, domain.Forbidden
	}
	if isDiscussionWake(a.wakeup.Reason) {
		if err := checkDiscussionWake(tx, a.wakeup); err != nil {
			return domain.MessageResult{}, err
		}
	}
	if in.ReplyToMessageID == "" && a.task.ID == "" && (len(recipients) > 0 || isDiscussionWake(a.wakeup.Reason)) {
		root, err := tx.RootBudgetActivity(a.turn.Scope, a.turn.DeliveryID)
		if err != nil {
			return domain.MessageResult{}, err
		}
		in.ReplyToMessageID = root.RootMessageID
	}
	if err := requireTaskHistoryMessage(tx, a.turn.Scope, a.task.ID, in.ReplyToMessageID); err != nil {
		return domain.MessageResult{}, err
	}
	sent, err := sendMessage(tx, events, a.turn.Scope, domain.MessageInput{Content: in.Content, ReplyToMessageID: in.ReplyToMessageID,
		RecipientMemberIDs: recipients, TaskID: a.task.ID}, a.member.ID, domain.SourceMember)
	if err != nil {
		return sent, err
	}
	if len(recipients) != 0 {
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

func memberHistory(r domain.Reader, a access, q domain.HistoryQuery) (domain.Page[domain.Message], error) {
	if a.task.ID == "" {
		return modelHistory(r, a.turn.Scope, q)
	}
	page, err := r.TaskHistory(a.turn.Scope, a.task.ID, q)
	if err != nil {
		return page, err
	}
	_, err = sanitizePreparationMessages(r, a.turn.Scope, page.Items)
	return page, err
}

func proposeChatWork(tx domain.Transaction, events *[]domain.Event, a access, in domain.ToolCreateTaskInput) (domain.MessageResult, error) {
	var out domain.MessageResult
	if a.wakeup.TaskID != "" || strings.TrimSpace(in.Title) == "" || !toolActive(a.turn) || a.turn.AcceptedAt == nil {
		return out, domain.Forbidden
	}
	if in.WorkspaceNeed == domain.ReadOnlyInvestigation && in.SourceMessageID != "" {
		source, err := tx.Message(a.turn.Scope, in.SourceMessageID)
		if err != nil {
			return out, err
		}
		if source.SourceKind == domain.SourceMember {
			return reserveInvestigation(tx, a.turn, source, in)
		}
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
	} else if found && routed.TaskID != "" {
		return out, domain.Forbidden
	}

	work := routeproposal.Workspace{Need: routeproposal.NoWorkspaceNeed, Limit: routeproposal.Unchanged, Target: routeproposal.NoTarget}
	switch in.WorkspaceNeed {
	case "", domain.TextWork:
		if in.GrantID != "" {
			return out, domain.Invalid
		}
	case domain.ReadOnlyInvestigation, domain.WorkspaceWrite:
		work.Need, work.Target = routeproposal.WorkspaceRead, routeproposal.CurrentProjectRoot
		if in.WorkspaceNeed == domain.WorkspaceWrite {
			work.Need = routeproposal.WorkspaceWrite
		}
		if in.GrantID != "" {
			work.Target, work.RootID = routeproposal.CandidateRoot, in.GrantID
		}
	default:
		return out, domain.Invalid
	}
	switch explicitDirectoryLimit(source.Content) {
	case domain.WorkNoDirectory:
		work.Limit = routeproposal.NoAccess
	case domain.WorkReadOnly:
		work.Limit = routeproposal.ReadOnly
	}
	proposal := routeproposal.Proposal{Intent: routeproposal.NewWork, GoalSummary: in.Title, ObjectiveMessageID: in.ObjectiveMessageID, Workspace: work}
	criterion := in.AcceptanceQuote
	if criterion == "" {
		criterion = in.Acceptance
	}
	if criterion != "" {
		proposal.Acceptance = &routeproposal.AcceptanceCriterion{MessageID: in.AcceptanceMessageID, Quote: criterion}
	}
	out.Decision, out.Task, err = admitChatProposal(tx, events, source, []domain.ID{a.member.ID}, proposal)
	return out, err
}

func auditPayload(v any) json.RawMessage {
	encoded, _ := json.Marshal(v)
	return encoded
}
