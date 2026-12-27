package platform

import (
	"errors"
	"regexp"
	"slices"
	"strings"

	"agentworkspace/internal/domain"
)

func linkTaskMessage(tx domain.Transaction, scope domain.Scope, taskID, messageID, actor domain.ID, reason string) error {
	if messageID == "" {
		return nil
	}
	_, err := tx.LinkTaskMessage(domain.TaskMessageLink{Scope: scope, TaskID: taskID, MessageID: messageID,
		LinkedBy: actor, Reason: reason, CreatedAt: now()})
	return err
}

func linkWorkInputQuote(tx domain.Transaction, taskID domain.ID, source domain.Message) error {
	if source.ReplyToMessageID == "" {
		return nil
	}
	if source.SubareaID == taskID {
		dispatch, err := tx.LatestMessageDispatch(source.Scope, source.ID)
		if errors.Is(err, domain.NotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if dispatch.Input == nil || dispatch.Input.SubareaID != taskID || dispatch.Input.ReplyToMessageID != source.ReplyToMessageID {
			return domain.Forbidden
		}
	}
	quoted, err := loadRouteQuote(tx, source.Scope, source.ReplyToMessageID)
	if err != nil {
		return err
	}
	if localRouteTextInScope(source.Scope, quoted) {
		return linkTaskMessage(tx, source.Scope, taskID, quoted.ID, domain.LocalUser, "linked_user_message")
	}
	if source.SubareaID == taskID && quoted.SourceKind == domain.SourceMember {
		return linkTaskMessage(tx, source.Scope, taskID, quoted.ID, domain.LocalUser, "linked_member_message")
	}
	return nil
}

func linkTaskOrigin(tx domain.Transaction, scope domain.Scope, taskID domain.ID, source domain.Message) error {
	if err := linkTaskMessage(tx, scope, taskID, source.ID, domain.Platform, "task_admission"); err != nil {
		return err
	}
	original, err := authoritySourceCurrent(tx, scope, source.ID)
	if err != nil {
		return err
	}
	if original.ID != source.ID {
		if err := linkTaskMessage(tx, scope, taskID, original.ID, domain.Platform, "user_request"); err != nil {
			return err
		}
	}
	input, err := tx.TaskTextSources(scope, original.ID)
	if errors.Is(err, domain.NotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := linkTaskMessage(tx, scope, taskID, input.PriorRequestID, domain.Platform, "prior_request"); err != nil {
		return err
	}
	if err := linkTaskMessage(tx, scope, taskID, input.ObjectiveMessageID, domain.Platform, "objective"); err != nil {
		return err
	}
	return linkTaskMessage(tx, scope, taskID, input.RequirementMessageID, domain.Platform, "requirement")
}

func applyChatTask(tx domain.Transaction, events *[]domain.Event, source domain.Message, taskID domain.ID, action string, handoverMemberID domain.ID) (*domain.Decision, *domain.Task, error) {
	if !localRouteTextInScope(source.Scope, source) {
		return nil, nil, domain.Forbidden
	}
	if action == "progress" || action == "discuss" || source.WorkHold || (action == "continue" && isProgressOnly(source.Content)) {
		return nil, nil, nil
	}
	switch action {
	case "supplement", "continue":
		if _, err := appendChatInput(tx, events, source, taskID, action, handoverMemberID); err != nil {
			return nil, nil, err
		}
		updated, err := tx.TaskView(source.Scope, taskID)
		return nil, &updated.Task, err
	case "handoff":
		task, err := tx.Task(source.Scope, taskID)
		if err != nil {
			return nil, nil, err
		}
		if err := activeChatAssignment(task); err != nil {
			return nil, nil, err
		}
		d, err := proposeTaskHandover(tx, events, source, task, handoverMemberID)
		return d, nil, err
	default:
		return nil, nil, domain.Invalid
	}
}

func activeChatAssignment(t domain.TaskDetails) error {
	if t.Mandate == nil || t.Mandate.Status != domain.MandateActive || t.Assignment == nil ||
		t.Assignment.Status != domain.AssignmentActive || t.Assignment.MandateID != t.Mandate.ID ||
		t.Status != domain.TaskOpen {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "任务当前没有可继续使用的分派"}
	}
	return nil
}

var progressQuery = regexp.MustCompile(`(?:进展|进度|修到哪|做到了哪|完成了吗|怎么样了)(?:如何|怎么样|怎样|到哪|多少|了|儿|里|呢|啊|呀|吗|现在|还有|大概|目前|\s)*[。？?！!]*$`)

func isProgressOnly(text string) bool {
	text = strings.TrimSpace(text)
	return progressQuery.MatchString(text) && !constraintDirective(text) && !strings.Contains(text, "继续") && !strings.Contains(text, "接手") && !strings.Contains(text, "补充")
}

func proposeTaskHandover(tx domain.Transaction, events *[]domain.Event, source domain.Message, task domain.TaskDetails, given domain.ID) (*domain.Decision, error) {
	if given == "" || given == task.Assignment.MemberID {
		return nil, domain.Invalid
	}
	member, err := tx.Member(source.Scope, given)
	if err != nil {
		return nil, err
	}
	p, err := policy(tx, source.Scope)
	if err != nil {
		return nil, err
	}
	eligible, err := eligibleWorker(tx, source.Scope, p, task.ID)
	if err != nil {
		return nil, err
	}
	if !eligible(member) {
		return nil, domain.Problem{Code: domain.Forbidden, Message: "该成员当前不能接手此任务，请核对执行资格和 Agent"}
	}
	d := domain.Decision{ID: newID(), Scope: source.Scope, TaskID: task.ID, TaskRevision: task.Revision, AssignmentID: task.Assignment.ID,
		MandateID: task.Mandate.ID, AuthorityGeneration: task.Mandate.AuthorityGeneration, Kind: domain.HandoverDecision,
		Relay: "task_owner", Status: domain.DecisionOpen, OwnerMemberID: task.Assignment.MemberID, AuthorMemberID: domain.LocalUser,
		SourceMessageID: source.ID, Version: 1, CreatedAt: now(),
		Question: domain.DecisionQuestion{Text: "确认由 " + member.Name + " 接手" + task.Title, Facts: source.Content, Action: domain.HandoverTask,
			PolicyRevision: p.Revision, Options: []domain.DecisionOption{
				{Label: "确认接手", Effect: "handover", MemberID: member.ID},
				{Label: "保持当前负责人", Effect: "dismiss"},
			}},
	}
	existing, err := tx.MatchingPendingDecision(d)
	if err == nil && existing.SourceMessageID == source.ID {
		return &existing, nil
	}
	if err != nil && !errors.Is(err, domain.NotFound) {
		return nil, err
	}
	if err := linkTaskMessage(tx, d.Scope, task.ID, source.ID, domain.LocalUser, "handover_request"); err != nil {
		return nil, err
	}
	if err := tx.SaveDecision(d); err != nil {
		return nil, err
	}
	emit(events, domain.EventDecision, d.Scope, d.ID)
	return &d, nil
}

func confirmWorkInput(tx domain.Transaction, events *[]domain.Event, a access, id domain.ID) (domain.TaskWorkInput, error) {
	var out domain.TaskWorkInput
	if id == "" || a.task.ID == "" || a.delegation != nil || a.attempt.ID == "" ||
		a.turn.AcceptedAt == nil || a.attempt.TaskRevision != a.task.Revision || a.task.Assignment.MemberID != a.member.ID {
		return out, domain.Forbidden
	}
	for q := (domain.PageQuery{Limit: 100}); ; {
		page, err := tx.WorkInputs(a.turn.Scope, a.task.ID, q)
		if err != nil {
			return out, err
		}
		if i := slices.IndexFunc(page.Items, func(w domain.TaskWorkInput) bool { return w.ID == id }); i >= 0 {
			out = page.Items[i]
			break
		}
		if page.NextCursor == "" {
			return out, domain.NotFound
		}
		q.Before = page.NextCursor
	}
	if out.TaskRevision != a.task.Revision || out.AssignmentID != a.task.Assignment.ID || out.MandateID != a.task.Mandate.ID {
		return out, domain.PreconditionFailed
	}
	if out.Status != "pending" {
		return out, domain.PreconditionFailed
	}
	delivered, err := workInputDelivered(tx, a.turn, id)
	if err != nil {
		return out, err
	}
	if !delivered {
		return out, domain.PreconditionFailed
	}
	at := now()
	if err := tx.ConsumeWorkInput(a.turn.Scope, id, a.turn.ID, a.attempt.ID, at); err != nil {
		return out, err
	}
	if err := acceptPublicationInput(tx, a.turn.Scope, out.SourceMessageID, a.turn.ID); err != nil {
		return out, err
	}
	out.Status = "consumed"
	emit(events, domain.EventTask, a.turn.Scope, a.task.ID)
	return out, nil
}

func readTaskProgress(r domain.Reader, dataDir string, a access, in domain.ToolReadTaskProgressInput) (domain.ToolReadTaskProgressResult, error) {
	taskID := in.TaskID
	var out domain.ToolReadTaskProgressResult
	if a.task.ID != "" && a.task.ID != taskID {
		return out, domain.Forbidden
	}
	t, err := r.TaskView(a.turn.Scope, taskID)
	if err != nil {
		return out, err
	}
	out = domain.ToolReadTaskProgressResult{TaskID: t.ID, Title: t.Title, Status: t.Status,
		AssigneeMemberID: t.AssigneeMemberID}
	owner := a.member.ID != "" && t.AssigneeMemberID == a.member.ID
	coordinator := false
	if !owner {
		p, err := policy(r, a.turn.Scope)
		if err != nil {
			return out, err
		}
		coordinator = teamCoordinator(p, a.member.ID)
	}
	if !owner && !coordinator {
		if in.ReportID != "" {
			return out, domain.Forbidden
		}
		return out, nil
	}
	attemptID := t.ActiveAttemptID
	if attemptID == "" {
		attemptID = t.CompletedAttemptID
	}
	if attemptID != "" {
		attempt, err := r.Attempt(a.turn.Scope.ProjectID, attemptID)
		if err != nil {
			return out, err
		}
		if attempt.TaskID != t.ID || attempt.ChannelID != a.turn.ChannelID {
			return out, domain.PreconditionFailed
		}
		out.AttemptState = attempt.State
		out.NeedsReconciliation = attempt.State == domain.RunUnknown
		if attempt.TurnID != "" {
			turn, err := r.Turn(attempt.TurnID)
			if err != nil {
				return out, err
			}
			if turn.TaskID != t.ID || turn.Scope != a.turn.Scope {
				return out, domain.PreconditionFailed
			}
			if turn.Reason == "" && turn.Receipt != nil {
				turn.Reason = turn.Receipt.Reason
			}
			out.AttemptReason = liveRunReason(turn, "", turn.ClaimToken)
			out.NeedsReconciliation = out.NeedsReconciliation || turn.State == domain.RunUnknown
		}
	}
	readDir, _ := taskArtifactReadDir(dataDir, a.turn.ProjectID, taskID)
	if readDir != "" {
		out.ArtifactReadDir = readDir
		if in.ReportID == "" {
			out.Artifacts = scanTaskArtifacts(readDir, "")
		}
	}
	for q := (domain.PageQuery{Limit: 100}); ; {
		delegations, err := r.Delegations(a.turn.Scope, taskID, q)
		if err != nil {
			return out, err
		}
		for _, d := range delegations.Items {
			if d.TaskRevision != t.Revision {
				continue
			}
			if readDir != "" {
				d.Artifacts = scanTaskArtifacts(readDir, taskArtifactSlot(d.AssignmentID, d.ID))
			}
			if d.ExecutionState == domain.RunUnknown || d.State == "awaiting_reconciliation" {
				out.NeedsReconciliation = true
			}
			out.Delegations = append(out.Delegations, d)
		}
		if delegations.NextCursor == "" || len(out.Delegations) >= 100 {
			break
		}
		q.Before = delegations.NextCursor
	}
	for q := (domain.PageQuery{Limit: 20}); ; {
		reports, err := r.WorkReports(a.turn.Scope, taskID, q)
		if err != nil {
			return out, err
		}
		for _, report := range reports.Items {
			if report.TaskRevision != t.Revision || in.ReportID != "" && report.ID != in.ReportID {
				continue
			}
			if in.ReportID != "" && readDir != "" {
				out.Artifacts = scanTaskArtifacts(readDir, taskArtifactSlot(report.AssignmentID, report.DelegationID))
			}
			out.Outcome = report.Outcome
			out.ReportID, out.LatestReport = report.ID, report.Report
			out.ReportMemberID, out.ReportTurnID, out.ReportDelegationID = report.MemberID, report.AuthorTurnID, report.DelegationID
			return out, nil
		}
		if reports.NextCursor == "" {
			break
		}
		q.Before = reports.NextCursor
	}
	if in.ReportID != "" {
		return out, domain.NotFound
	}
	return out, nil
}

func (s *Service) answerTaskHandover(tx domain.Transaction, events *[]domain.Event, d domain.Decision, p domain.Policy, t domain.TaskDetails,
	option domain.DecisionOption, in domain.AnswerInput, answer domain.Message, worker domain.ID) error {
	if d.AuthorMemberID == domain.LocalUser {
		if t.Assignment == nil || t.Assignment.Status != domain.AssignmentActive || t.Assignment.ID != d.AssignmentID ||
			t.Status != domain.TaskOpen {
			return domain.PreconditionFailed
		}
		if option.Effect == "dismiss" && in.MemberID == "" {
			return nil
		}
		if option.Effect != "handover" || worker != option.MemberID {
			return domain.Invalid
		}
	} else if t.Status != domain.TaskHandoverPending {
		return domain.Conflict
	}
	if option.Effect == "cancel" && in.MemberID == "" {
		_, err := cancelTask(tx, events, d.Scope, t, answer.Content)
		return err
	}
	if worker == "" || worker == d.OwnerMemberID || t.Mandate == nil || t.Mandate.Status != domain.MandateActive {
		return domain.Invalid
	}
	member, err := tx.Member(d.Scope, worker)
	if err != nil {
		return err
	}
	eligible, err := eligibleWorker(tx, d.Scope, p, t.ID)
	if err != nil {
		return err
	}
	if !eligible(member) {
		return domain.Problem{Code: domain.Forbidden, Message: "接手成员已不可用，请重新选择负责人"}
	}
	if t.Assignment != nil && t.Assignment.Status == domain.AssignmentActive {
		previous := *t.Assignment
		previous.Status, previous.EndedAt = domain.AssignmentCancelled, &answer.CreatedAt
		if err := tx.SaveAssignment(previous); err != nil {
			return err
		}
	}
	if err := tx.EndMandate(d.Scope, t.Mandate.ID, domain.MandateSuperseded, answer.Content, answer.CreatedAt); err != nil {
		return err
	}
	t.Status, t.AssigneeMemberID, t.ActiveAttemptID = domain.TaskOpen, worker, ""
	if err := tx.SaveTask(t.Task); err != nil {
		return err
	}
	authority := admissionAuthority{source: t.Mandate.OriginMessageID, kind: domain.ExplicitAuthority,
		generation: t.Mandate.AuthorityGeneration + 1}
	_, assignment, err := assignAuthorized(tx, d.Scope, t.Task, worker, p, authority)
	if err != nil {
		return err
	}
	if err := linkTaskMessage(tx, d.Scope, t.ID, answer.ID, domain.LocalUser, "handover_confirmation"); err != nil {
		return err
	}
	if _, err := enqueue(tx, events, answer, assignment.MemberID, domain.Wakeup{Reason: "authorized_work", TaskID: t.ID, AssignmentID: assignment.ID}); err != nil {
		return err
	}
	if in.Permanent {
		member.Lifecycle, member.TaskID = domain.Permanent, ""
		if err := tx.SaveMember(member); err != nil {
			return err
		}
		emit(events, domain.EventMember, d.Scope, worker)
	}
	emit(events, domain.EventTask, d.Scope, t.ID)
	return nil
}
