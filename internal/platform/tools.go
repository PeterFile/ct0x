package platform

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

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
	_ = s.db.View(ctx, func(r domain.Reader) error {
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
			case domain.ToolHandbackWork, domain.ToolReadArtifact, domain.ToolPublishArtifact:
			default:
				return a, domain.Forbidden
			}
			d, err := delegatedWake(r, a.wakeup, a.task, a.policy)
			if err != nil {
				return a, err
			}
			a.delegation = &d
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
	if in.TaskID != a.task.ID || a.attempt.ID == "" {
		return out, domain.Forbidden
	}
	seal, unlock, err := s.submissionWorktreeSeal(ctx, a.turn.ProjectID, in.TaskID, a.attempt.ID)
	if err != nil {
		return out, err
	}
	defer unlock()
	return memberMutation(ctx, s, id, call, in.IdempotencyKey, func(tx domain.Transaction, events *[]domain.Event, a access) (domain.Submission, error) {
		if in.TaskID != a.task.ID || a.attempt.ID == "" {
			return domain.Submission{}, domain.Forbidden
		}
		return submit(tx, events, a.turn.Scope, in.TaskID, domain.SubmissionInput{AttemptID: a.attempt.ID, Summary: in.Summary, Artifacts: in.Artifacts}, a.member.ID, seal)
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
			return modelHistory(r, a.turn.Scope, domain.HistoryQuery{PageQuery: toolPage(in)})
		})
	case domain.ToolReadHistory:
		in, ok := call.Input.(domain.ToolReadHistoryInput)
		if !ok {
			return nil, domain.Invalid
		}
		return s.readTool(ctx, id, call.Name, func(r domain.Reader, a access) (any, error) {
			scope := a.turn.Scope
			if in.MessageID != "" {
				item, err := sharedExperience(r, a.wakeup)
				if err != nil {
					return nil, err
				}
				if in.MessageID == item.OriginalMessageID || in.MessageID == item.ConfirmationMessageID ||
					(item.Retirement != nil && in.MessageID == item.Retirement.RetirementMessageID) {
					scope.ThreadID = ""
				}
			}
			return modelHistory(r, scope, domain.HistoryQuery{PageQuery: toolPage(in.ToolPage), MessageID: in.MessageID})
		})
	case domain.ToolSearchHistory:
		in, ok := call.Input.(domain.ToolSearchHistoryInput)
		if !ok || strings.TrimSpace(in.Query) == "" {
			return nil, domain.Invalid
		}
		return s.readTool(ctx, id, call.Name, func(r domain.Reader, a access) (any, error) {
			return modelHistory(r, a.turn.Scope, domain.HistoryQuery{PageQuery: toolPage(in.ToolPage), Text: in.Query})
		})
	case domain.ToolSendMessage:
		in, ok := call.Input.(domain.ToolSendMessageInput)
		if !ok {
			return nil, domain.Invalid
		}
		return memberMutation(ctx, s, id, call, in.IdempotencyKey, func(tx domain.Transaction, events *[]domain.Event, a access) (domain.MessageResult, error) {
			out, err := memberMessage(tx, events, a, in)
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
		return memberMutation(ctx, s, id, call, in.IdempotencyKey, func(tx domain.Transaction, events *[]domain.Event, a access) (domain.Task, error) {
			input := domain.TaskInput{Title: in.Title, Description: in.Description, Acceptance: in.Acceptance}
			if a.task.ID != "" {
				return splitTask(tx, events, a, input)
			}
			return createTask(tx, events, a.turn.Scope, input)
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
		return s.toolReadArtifact(ctx, id, in, call.DeferReceipt)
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
			return r.Experiences(a.turn.Scope, in.Query, toolPage(in.ToolPage))
		})
	case domain.ToolRecordExperience:
		in, ok := call.Input.(domain.ToolRecordExperienceInput)
		if !ok {
			return nil, domain.Invalid
		}
		return memberMutation(ctx, s, id, call, in.IdempotencyKey, func(tx domain.Transaction, events *[]domain.Event, a access) (domain.ProjectExperience, error) {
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
		Relay: "origin_thread", Status: domain.DecisionOpen, AuthorMemberID: a.member.ID, AuthorTurnID: a.turn.ID, Version: 1, CreatedAt: now(),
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
			directoryBlock, err := threadDirectoryRestriction(tx, d.Scope, op == domain.WorkspaceWrite)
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
	if !readyProvider(s.providerStatus(member.ProviderID)) {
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

func memberMessage(tx domain.Transaction, events *[]domain.Event, a access, in domain.ToolSendMessageInput) (domain.MessageResult, error) {
	scope := a.turn.Scope
	if strings.TrimSpace(in.Content) == "" {
		return domain.MessageResult{}, domain.Invalid
	}
	if a.delegation != nil {
		return domain.MessageResult{}, domain.Forbidden
	}
	recipients := slices.Compact(slices.Clone(in.RecipientMemberIDs))
	if len(recipients) > 1 || slices.Contains(recipients, a.member.ID) {
		return domain.MessageResult{}, domain.Invalid
	}
	sent, err := sendMessage(tx, events, scope, domain.MessageInput{Content: in.Content, ReplyToMessageID: in.ReplyToMessageID, Routing: domain.RoutePublic},
		a.member.ID, domain.SourceMember)
	if err != nil {
		return sent, err
	}
	if len(recipients) == 0 && a.task.ID == "" {
		sent.Task, err = admitInvestigation(tx, events, a.turn, sent.Message)
		if err != nil {
			return sent, err
		}
	}
	d, err := activeDiscussion(tx, a.turn, in.ReplyToMessageID)
	if err != nil {
		return sent, err
	}
	if len(recipients) == 0 {
		if d.OriginMessageID == "" || d.Closed {
			return sent, nil
		}
		err := relayDiscussion(tx, events, a.turn, d, sent.Message, &sent.Deliveries)
		return sent, err
	}
	if a.task.ID != "" {
		return sent, domain.Forbidden
	}
	p, err := policy(tx, scope)
	if err != nil {
		return sent, err
	}
	if !p.Enabled || p.DiscussionBudget == 0 || p.MaxInviteHops == 0 {
		return sent, domain.Forbidden
	}
	if d.Closed {
		return sent, nil
	}
	if d.OriginMessageID != "" && (d.TargetedWakes >= p.DiscussionBudget || d.InviteHops >= p.MaxInviteHops ||
		d.TargetedWakes >= d.MaxTargetedWakes || d.InviteHops >= d.MaxInviteHops) {
		return sent, stopDiscussion(tx, events, a.turn, d, sent.Message)
	}
	var trigger domain.ID
	if d.OriginMessageID == "" {
		delivery, err := tx.Delivery(scope, a.turn.DeliveryID)
		if err != nil {
			return sent, err
		}
		trigger = delivery.MessageID
		d = domain.Discussion{Scope: scope, OriginMessageID: sent.Message.ID, RootInviterID: a.member.ID, MaxInviteHops: p.MaxInviteHops,
			MaxTargetedWakes: p.DiscussionBudget, CreatedAt: sent.Message.CreatedAt}
		if err := tx.InsertDiscussion(d); err != nil {
			return sent, err
		}
	}
	target, err := tx.Member(scope, recipients[0])
	if err != nil {
		return sent, err
	}
	if target.Status != domain.MemberActive || target.TaskID != "" {
		return sent, domain.Forbidden
	}
	del, err := enqueue(tx, events, sent.Message, target.ID, domain.Wakeup{Reason: "discussion_invitation"})
	if err != nil {
		return sent, err
	}
	sent.Deliveries = append(sent.Deliveries, del)
	err = tx.InsertDiscussionEvent(domain.DiscussionEvent{Scope: scope, OriginMessageID: d.OriginMessageID, MessageID: sent.Message.ID,
		SourceMessageID: sent.Message.ID, TriggerMessageID: trigger, Kind: domain.DiscussionInvite, ActorID: a.member.ID, RecipientID: target.ID, DeliveryID: del.ID,
		RelatedInvitationID: d.LatestInvitationID, CreatedAt: sent.Message.CreatedAt})
	return sent, err
}

func activeDiscussion(r domain.Reader, t domain.Turn, quote domain.ID) (domain.Discussion, error) {
	delivery, err := r.Delivery(t.Scope, t.DeliveryID)
	if err != nil {
		return domain.Discussion{}, err
	}
	d, err := r.Discussion(t.Scope, delivery.MessageID)
	if err == nil {
		return d, nil
	}
	if !errors.Is(err, domain.NotFound) {
		return d, err
	}
	if quote == "" {
		return domain.Discussion{}, nil
	}
	d, err = r.Discussion(t.Scope, quote)
	if errors.Is(err, domain.NotFound) {
		return domain.Discussion{}, nil
	}
	return d, err
}

func relayDiscussion(tx domain.Transaction, events *[]domain.Event, t domain.Turn, d domain.Discussion, m domain.Message, deliveries *[]domain.Delivery) error {
	e := domain.DiscussionEvent{Scope: t.Scope, OriginMessageID: d.OriginMessageID, MessageID: m.ID, SourceMessageID: m.ID,
		Kind: domain.DiscussionReply, ActorID: t.MemberID, RecipientID: d.RootInviterID, RelatedInvitationID: d.LatestInvitationID, CreatedAt: m.CreatedAt}
	if t.MemberID == d.RootInviterID {
		e.Kind, e.RecipientID = domain.DiscussionResolve, ""
	}
	if e.Kind == domain.DiscussionReply {
		p, err := policy(tx, t.Scope)
		if err != nil {
			return err
		}
		if p.Enabled && d.TargetedWakes < min(p.DiscussionBudget, d.MaxTargetedWakes) {
			owner, err := tx.Member(t.Scope, d.RootInviterID)
			if err != nil && !errors.Is(err, domain.NotFound) {
				return err
			}
			if owner.Status == domain.MemberActive {
				delivery, err := enqueue(tx, events, m, owner.ID, domain.Wakeup{Reason: "discussion_reply"})
				if err != nil {
					return err
				}
				e.DeliveryID = delivery.ID
				*deliveries = append(*deliveries, delivery)
			}
		}
		if e.DeliveryID == "" {
			return stopDiscussion(tx, events, t, d, m)
		}
	}
	return tx.InsertDiscussionEvent(e)
}

func stopDiscussion(tx domain.Transaction, events *[]domain.Event, t domain.Turn, d domain.Discussion, m domain.Message) error {
	e := domain.DiscussionEvent{Scope: t.Scope, OriginMessageID: d.OriginMessageID, MessageID: m.ID, SourceMessageID: m.ID,
		Kind: domain.DiscussionResolve, ActorID: t.MemberID, RelatedInvitationID: d.LatestInvitationID, CreatedAt: m.CreatedAt}
	if err := tx.InsertDiscussionEvent(e); err != nil {
		return err
	}
	err := tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: t.Scope, ActorID: domain.Platform, Type: "discussion_budget_exhausted",
		EntityType: "turn", EntityID: t.ID, Payload: auditPayload(map[string]any{"discussion_origin": d.OriginMessageID, "targeted_wakes": d.TargetedWakes}), CreatedAt: now()})
	emit(events, domain.EventTurn, t.Scope, t.ID)
	return err
}

func auditPayload(v any) json.RawMessage {
	encoded, _ := json.Marshal(v)
	return encoded
}
