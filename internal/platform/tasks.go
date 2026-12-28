package platform

import (
	"context"
	"strings"

	"agentworkspace/internal/coordination/publication"
	"agentworkspace/internal/domain"
)

func createTask(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, in domain.TaskInput, repositories []domain.ProjectRepository) (domain.Task, error) {
	if strings.TrimSpace(in.Title) == "" {
		return domain.Task{}, domain.Invalid
	}
	if in.Kind == "" {
		in.Kind = domain.GeneralTask
	}
	t := domain.Task{ID: newID(), ProjectID: scope.ProjectID, ChannelID: scope.ChannelID, TaskInput: in, Status: domain.TaskOpen, Revision: 1, CreatedAt: now()}
	if err := tx.SaveTask(t); err != nil {
		return t, err
	}
	if in.RepositoryIDs != nil {
		for _, repo := range repositories {
			if err := verifyTaskRepository(tx, repo); err != nil {
				return t, err
			}
		}
		if err := tx.InsertTaskRepositories(t, repositories); err != nil {
			return t, err
		}
	}
	if len(in.DependsOn) > 0 {
		if err := replaceTaskDependencies(tx, t, in.DependsOn); err != nil {
			return t, err
		}
	}
	emit(events, domain.EventTask, scope, t.ID)
	return t, nil
}

func (s *Service) CreateTask(ctx context.Context, scope domain.Scope, in domain.TaskInput, m domain.Mutation) (domain.Task, error) {
	repositories, selectionErr := s.selectTaskRepositories(ctx, scope, in.RepositoryIDs)
	var prompt publicationPrompt
	if selectionErr == nil {
		prompt = s.publicationPrompt(ctx, scope, publication.Task(in), repositories)
	}
	return mutateScope(ctx, s, "create_task", domain.LocalUser, scope, m, func(tx domain.Transaction, events *[]domain.Event) (domain.Task, error) {
		if selectionErr != nil {
			return domain.Task{}, selectionErr
		}
		if in.AssigneeMemberID != "" {
			p, err := policy(tx, scope)
			if err != nil {
				return domain.Task{}, err
			}
			source, err := recordMessage(tx, events, scope, domain.LocalUser, domain.SourceUser, strings.Join([]string{in.Title, in.Description, in.Requirement}, "\n"))
			if err != nil {
				return domain.Task{}, err
			}
			task, err := admitTask(tx, events, p, in, source, admissionAuthority{kind: domain.ExplicitAuthority, generation: 1, repositories: repositories})
			if err != nil {
				return task, err
			}
			return task, prompt.record(tx, events, source, task.ID, domain.PublicationInitial)
		}
		task, err := createTask(tx, events, scope, in, repositories)
		if err == nil && prompt.Action != "" {
			text := strings.Join([]string{in.Title, in.Description, in.Requirement}, "\n")
			source, sourceErr := recordTaskMessage(tx, events, scope, task.ID, domain.LocalUser, domain.SourceUser, text)
			if sourceErr != nil {
				return task, sourceErr
			}
			if err := linkTaskMessage(tx, scope, task.ID, source.ID, domain.LocalUser, "publication_request"); err != nil {
				return task, err
			}
			err = publicationNotice(tx, events, scope, task.ID, "任务尚未指派负责人，工作台无法核实发布目标。请在任务完成后重新提出发布请求。")
		}
		task.Status = domain.TaskQueued
		return task, err
	})
}

type admissionAuthority struct {
	repositories []domain.ProjectRepository
	source       domain.ID
	kind         domain.AuthorityKind
	generation   int64
}

func assignAuthorized(tx domain.Transaction, scope domain.Scope, task domain.Task, member domain.ID, p domain.Policy, auth admissionAuthority) (domain.Mandate, domain.Assignment, error) {
	var a domain.Assignment
	m := domain.Mandate{ID: newID(), Scope: scope, TaskID: task.ID, TaskRevision: task.Revision, AuthorityGeneration: auth.generation,
		AuthorityKind: auth.kind, PolicyRevision: p.Revision, OriginMessageID: auth.source, Objective: task.Title, Description: task.Description,
		Requirement: task.Requirement, AssigneeMemberID: member, Status: domain.MandateActive, CreatedAt: now()}
	if member != "" {
		worker, err := tx.Member(scope, member)
		if err != nil {
			return m, a, err
		}
		if worker.Status != domain.MemberActive || (worker.TaskID != "" && worker.TaskID != task.ID) {
			return m, a, domain.Forbidden
		}
	}
	if err := tx.InsertMandate(m); err != nil {
		return m, a, err
	}
	if member != "" {
		a = domain.Assignment{ID: newID(), ProjectID: scope.ProjectID, ChannelID: scope.ChannelID, TaskID: task.ID, MandateID: m.ID,
			MemberID: member, Status: domain.AssignmentActive, CreatedAt: m.CreatedAt}
		if err := tx.SaveAssignment(a); err != nil {
			return m, a, err
		}
	}
	return m, a, nil
}

func admitTask(tx domain.Transaction, events *[]domain.Event, p domain.Policy, in domain.TaskInput, notice domain.Message, auth admissionAuthority) (domain.Task, error) {
	t, err := createTask(tx, events, notice.Scope, in, auth.repositories)
	if err != nil {
		return t, err
	}
	return admitCreatedTask(tx, events, p, t, notice, auth)
}

func admitCreatedTask(tx domain.Transaction, events *[]domain.Event, p domain.Policy, t domain.Task, notice domain.Message, auth admissionAuthority) (domain.Task, error) {
	_, a, err := assignAuthorized(tx, notice.Scope, t, t.AssigneeMemberID, p, auth)
	if err != nil {
		return t, err
	}
	return queueNewTask(tx, events, notice.Scope, t, a, notice)
}

func queueNewTask(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, t domain.Task, a domain.Assignment, notice domain.Message) (domain.Task, error) {
	if err := seedTask(tx, events, scope, t, a, notice); err != nil {
		return t, err
	}
	if len(t.DependsOn) > 0 {
		view, err := tx.TaskView(scope, t.ID)
		return view.Task, err
	}
	t.Status = domain.TaskQueued
	return t, nil
}

func recordMessage(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, actor domain.ID, source domain.SourceKind, content string) (domain.Message, error) {
	return recordAnnouncement(tx, events, scope, "", actor, source, content)
}

func recordTaskMessage(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, task, actor domain.ID, source domain.SourceKind, content string) (domain.Message, error) {
	return insertMessage(tx, events, domain.Message{ID: newID(), Scope: scope, SubareaID: task, TaskID: task, SenderID: actor, SourceKind: source, Content: content, CreatedAt: now()})
}

func freezeAssignedTasks(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, member domain.Member) error {
	if err := suppressTeamDelegations(tx, events, scope, member.ID); err != nil {
		return err
	}
	tasks, err := tx.TasksByAssignee(domain.Scope{ProjectID: scope.ProjectID, ChannelID: scope.ChannelID}, member.ID)
	if err != nil {
		return err
	}
	for _, t := range tasks {
		if t.Status != domain.TaskOpen {
			continue
		}
		ts := domain.Scope{ProjectID: t.ProjectID, ChannelID: t.ChannelID}
		details, err := tx.Task(ts, t.ID)
		if err != nil {
			return err
		}
		if details.Assignment == nil || details.Mandate == nil {
			continue
		}
		at := now()
		a := *details.Assignment
		a.Status, a.EndedAt = domain.AssignmentCancelled, &at
		if err := tx.SaveAssignment(a); err != nil {
			return err
		}
		t.Status = domain.TaskHandoverPending
		if err := tx.SaveTask(t); err != nil {
			return err
		}
		m, err := recordTaskMessage(tx, events, ts, t.ID, domain.Platform, domain.SourcePlatform, "成员已退出，任务等待交接")
		if err != nil {
			return err
		}
		p, err := policy(tx, ts)
		if err != nil {
			return err
		}
		options := []domain.DecisionOption{{Label: "取消任务", Effect: "cancel"}}
		if p.CoordinatorMemberID != "" && p.CoordinatorMemberID != member.ID {
			options = append([]domain.DecisionOption{{Label: "转交协调员", Effect: "handover", MemberID: p.CoordinatorMemberID}}, options...)
		}
		d := domain.Decision{ID: newID(), Scope: ts, TaskID: t.ID, TaskRevision: t.Revision, AssignmentID: a.ID, MandateID: details.Mandate.ID,
			AuthorityGeneration: details.Mandate.AuthorityGeneration, OwnerMemberID: member.ID, Kind: domain.HandoverDecision, Relay: "task_owner",
			Status: domain.DecisionOpen, SourceMessageID: m.ID, AuthorMemberID: domain.Platform, Version: 1, CreatedAt: at,
			Question: domain.DecisionQuestion{Text: "选择新负责人或取消任务", Action: domain.HandoverTask, PolicyRevision: p.Revision, Options: options}}
		if err := tx.SaveDecision(d); err != nil {
			return err
		}
		emit(events, domain.EventTask, ts, t.ID)
		emit(events, domain.EventDecision, ts, d.ID)
	}
	return nil
}

func cancelTask(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, t domain.TaskDetails, reason string) (domain.Task, error) {
	if t.Status == domain.TaskCompleted || t.Status == domain.TaskCancelled {
		return t.Task, domain.Conflict
	}
	at := now()
	if t.ActiveAttemptID != "" {
		a, err := tx.Attempt(scope.ProjectID, t.ActiveAttemptID)
		if err != nil {
			return t.Task, err
		}
		if unclaimedAttempt(a) {
			if _, err := cancelUnclaimedAttempt(tx, events, &a, at); err != nil {
				return t.Task, err
			}
		}
	}
	if t.Mandate != nil {
		if err := tx.EndMandate(scope, t.Mandate.ID, domain.MandateRevoked, reason, at); err != nil {
			return t.Task, err
		}
	}
	if t.Assignment != nil {
		a := *t.Assignment
		a.Status, a.EndedAt = domain.AssignmentCancelled, &at
		if err := tx.SaveAssignment(a); err != nil {
			return t.Task, err
		}
	}
	if err := revokePublication(tx, events, scope, t.ID); err != nil {
		return t.Task, err
	}
	t.Status, t.CancelledAt, t.CancelReason = domain.TaskCancelled, &at, reason
	if err := tx.SaveTask(t.Task); err != nil {
		return t.Task, err
	}
	emit(events, domain.EventTask, scope, t.ID)
	return t.Task, releaseTaskTeam(tx, events, scope, t.ID)
}

func interruptTaskTurns(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, id domain.ID) ([]domain.Turn, error) {
	var signals []domain.Turn
	active, err := tx.ActiveTurns()
	if err != nil {
		return nil, err
	}
	at := now()
	for _, turn := range active {
		if turn.Scope != scope || turn.TaskID != id {
			continue
		}
		if turn.State == domain.RunUnknown || turn.State == domain.RunCancelRequested {
			continue
		}
		if err := requestTurnStop(tx, events, &turn, at); err != nil {
			return nil, err
		}
		signals = append(signals, turn)
	}
	return signals, nil
}

func (s *Service) CancelTask(ctx context.Context, scope domain.Scope, id domain.ID, reason string, m domain.Mutation) (domain.Task, error) {
	var signals []domain.Turn
	out, err := mutateScope(ctx, s, "cancel_task:"+string(id), domain.LocalUser, scope, m, func(tx domain.Transaction, events *[]domain.Event) (domain.Task, error) {
		t, err := tx.Task(scope, id)
		if err != nil {
			return t.Task, err
		}
		result, err := cancelTask(tx, events, scope, t, reason)
		if err != nil {
			return result, err
		}
		signals, err = interruptTaskTurns(tx, events, scope, id)
		if err != nil {
			return result, err
		}
		result.Status = domain.TaskStopped
		return result, nil
	})
	if err == nil {
		s.signalCancellation(ctx, signals)
	}
	return out, err
}

func (s *Service) AddWorkInput(ctx context.Context, scope domain.Scope, id domain.ID, in domain.WorkInput, m domain.Mutation) (domain.TaskWorkInput, error) {
	prompt := s.taskPublicationPrompt(ctx, scope, id, publication.Input(in))
	return mutateScope(ctx, s, "add_work_input:"+string(id), domain.LocalUser, scope, m, func(tx domain.Transaction, events *[]domain.Event) (domain.TaskWorkInput, error) {
		return prompt.addInput(tx, events, scope, id, in)
	})
}

func addWorkInput(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, id domain.ID, in domain.WorkInput, source domain.Message) (domain.TaskWorkInput, error) {
	var w domain.TaskWorkInput
	t, err := tx.Task(scope, id)
	if err != nil {
		return w, err
	}
	if t.Status == domain.TaskCompleted && source.ID == "" && in.Constraint == "" {
		if err := reopenTask(tx, events, scope, t, ""); err != nil {
			return w, err
		}
		t, err = tx.Task(scope, id)
		if err != nil {
			return w, err
		}
	}
	if t.Status != domain.TaskOpen || t.Mandate == nil || t.Assignment == nil ||
		t.Assignment.Status != domain.AssignmentActive || t.Assignment.MandateID != t.Mandate.ID {
		return w, domain.Conflict
	}
	p, err := taskAuthority(tx, scope, t)
	if err != nil {
		return w, err
	}
	if source.ID == "" {
		source, err = recordTaskMessage(tx, events, scope, id, domain.LocalUser, domain.SourceUser, in.Content)
		if err != nil {
			return w, err
		}
	}
	if !localRouteTextInScope(scope, source) || source.Content != in.Content {
		return w, domain.Forbidden
	}
	return addAuthorizedWorkInput(tx, events, t, p, in, source)
}

func addAuthorizedWorkInput(tx domain.Transaction, events *[]domain.Event, t domain.TaskDetails, p domain.Policy, in domain.WorkInput, source domain.Message) (domain.TaskWorkInput, error) {
	var w domain.TaskWorkInput
	scope, id := source.Scope, t.ID
	if err := linkTaskMessage(tx, scope, id, source.ID, source.SenderID, "task_input"); err != nil {
		return w, err
	}
	if err := linkWorkInputQuote(tx, id, source); err != nil {
		return w, err
	}
	w = domain.TaskWorkInput{ID: newID(), Scope: scope, Content: in.Content, TaskID: id, TaskRevision: t.Revision, AssignmentID: t.Assignment.ID,
		MandateID: t.Mandate.ID, WorkerMemberID: t.Assignment.MemberID, SourceMessageID: source.ID, Status: "pending", CreatedAt: now()}
	if in.Constraint == "" && in.ConstraintMode != "" {
		return w, domain.Invalid
	}
	if in.ConstraintMode == "" {
		in.ConstraintMode = domain.AppendWorkConstraint
	}
	if in.ConstraintMode != domain.AppendWorkConstraint && in.ConstraintMode != domain.ReplaceWorkConstraint {
		return w, domain.Invalid
	}
	if in.Constraint != "" {
		if len(in.Constraint) > 1024 {
			return w, domain.Problem{Code: domain.Invalid, Message: "约束超过 1024 字节"}
		}
		head, err := tx.TaskFactHead(scope, id)
		if err != nil {
			return w, err
		}
		if in.ConstraintMode == domain.AppendWorkConstraint && t.Revision > 1 && head.TaskRevision != t.Revision {
			return w, domain.Problem{Code: domain.PreconditionFailed, Message: "任务约束版本已变化，请重新查看后补充"}
		}
		t.Revision++
		t.ActiveAttemptID, t.Status = "", domain.TaskOpen
		if err := tx.SaveTask(t.Task); err != nil {
			return w, err
		}
		w.TaskRevision = t.Revision
		w.BeforeRevision, w.BeforeConstraint = head.ConstraintRevision, head.Constraint
		w.AfterRevision, w.Constraint = w.BeforeRevision+1, in.Constraint
		if err := tx.InsertContextFact(domain.ContextFact{Scope: scope, TaskID: id, TaskRevision: t.Revision, Revision: head.Revision + 1,
			Kind: domain.FactConstraint, Content: in.Constraint, SourceMessageID: source.ID, SourceSequence: source.Sequence, ConfirmedAt: now(),
			Slot: constraintSlot(in.ConstraintMode)}); err != nil {
			return w, err
		}
		previous := *t.Assignment
		at := now()
		previous.Status, previous.EndedAt = domain.AssignmentCompleted, &at
		if err := tx.SaveAssignment(previous); err != nil {
			return w, err
		}
		if err := tx.EndMandate(scope, t.Mandate.ID, domain.MandateSuperseded, "用户更新任务约束", at); err != nil {
			return w, err
		}
		carry := admissionAuthority{source: t.Mandate.OriginMessageID, kind: t.Mandate.AuthorityKind,
			generation: t.Mandate.AuthorityGeneration + 1}
		mandate, assignment, err := assignAuthorized(tx, scope, t.Task, previous.MemberID, p, carry)
		if err != nil {
			return w, err
		}
		t.Mandate, t.Assignment = &mandate, &assignment
		w.MandateID, w.AssignmentID = mandate.ID, assignment.ID
	}
	if err := tx.InsertWorkInput(w); err != nil {
		return w, err
	}
	if in.Constraint != "" {
		notice, err := recordTaskMessage(tx, events, scope, id, domain.Platform, domain.SourcePlatform, "任务约束已更新，请按最新要求继续工作")
		if err != nil {
			return w, err
		}
		if err := tx.InsertConstraintImpact(scope, domain.ConstraintImpact{ID: newID(), InputID: w.ID, TaskID: id,
			TaskRevision: t.Revision, Kind: "constraint_confirmed", RefID: w.ID, NoticeMessageID: notice.ID, CreatedAt: now()}); err != nil {
			return w, err
		}
	}
	if _, err := enqueue(tx, events, source, t.Assignment.MemberID, domain.Wakeup{Reason: "task_input", TaskID: id, AssignmentID: t.Assignment.ID}); err != nil {
		return w, err
	}
	if retried, err := retryExecutorOnInput(tx, events, t, source, ""); err != nil || retried {
		return w, err
	}
	emit(events, domain.EventTask, scope, id)
	return w, nil
}

func retryExecutorOnInput(tx domain.Transaction, events *[]domain.Event, t domain.TaskDetails, source domain.Message, authorTurn domain.ID) (bool, error) {
	if t.ActiveAttemptID == "" || t.Assignment == nil || source.SenderID != domain.LocalUser {
		return false, nil
	}
	x, err := tx.CurrentExecutorSwitch(t.Assignment.ID)
	if err != nil || x.Status != domain.SwitchReady || x.DeliveryID == "" || authorTurn != "" && authorTurn != x.TurnID {
		return false, err
	}
	failed, err := tx.ExecutorRetrySource(t, x)
	if err != nil || failed.ID == "" || source.CreatedAt.Before(failed.UpdatedAt) {
		return false, err
	}
	current, err := tx.TaskView(source.Scope, t.ID)
	if err != nil || current.RetryExecutorSwitch == nil || current.RetryExecutorSwitch.ID != x.ID || !current.Startable {
		return false, err
	}
	_, err = startTaskAttempt(tx, events, source.Scope, t, x)
	return true, err
}
