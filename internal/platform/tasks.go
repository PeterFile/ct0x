package platform

import (
	"context"
	"errors"
	"slices"
	"strings"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/scheduler"
)

func createTask(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, in domain.TaskInput) (domain.Task, error) {
	return createTaskWithDependencies(tx, events, scope, in, "")
}

func createTaskWithDependencies(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, in domain.TaskInput, authorizer domain.ID) (domain.Task, error) {
	if strings.TrimSpace(in.Title) == "" || strings.TrimSpace(in.Acceptance) == "" {
		return domain.Task{}, domain.Invalid
	}
	if in.Kind == "" {
		in.Kind = domain.GeneralTask
	}
	t := domain.Task{ID: newID(), ProjectID: scope.ProjectID, ChannelID: scope.ChannelID, TaskInput: in, Status: domain.TaskOpen, Revision: 1, CreatedAt: now()}
	if err := tx.SaveTask(t); err != nil {
		return t, err
	}
	t.Dependencies = nil
	for _, input := range in.Dependencies {
		if input.ReadyWhen == "" {
			input.ReadyWhen = domain.DependencyAccepted
		}
		if input.DependencyTaskID == "" {
			return t, domain.Invalid
		}
		source, err := input.SourceChannel.Resolve(scope)
		if err != nil {
			return t, err
		}
		input.SourceChannel = source
		dep := domain.Dependency{DependencyInput: input, TaskID: t.ID, CreatedAt: t.CreatedAt}
		if source.Crosses(scope) {
			if authorizer != domain.LocalUser {
				return t, domain.Forbidden
			}
			if dep.Pin == nil {
				return t, domain.Invalid
			}
			dep.CrossScopeAuthorizedBy = authorizer
		}
		if _, err := tx.Task(source.Scope(), dep.DependencyTaskID); err != nil {
			return t, err
		}
		if dep.Pin != nil {
			sub, err := loadPinSubmission(tx, dep)
			if err != nil {
				return t, err
			}
			if err := checkPin(dep, sub); err != nil {
				return t, err
			}
		}
		if err := tx.SaveDependency(scope, dep); err != nil {
			return t, err
		}
		t.Dependencies = append(t.Dependencies, dep.DependencyInput)
	}
	emit(events, domain.EventTask, scope, t.ID)
	return t, nil
}

func (s *Service) CreateTask(ctx context.Context, scope domain.Scope, in domain.TaskInput, m domain.Mutation) (domain.Task, error) {
	return mutateScope(ctx, s, "create_task", domain.LocalUser, scope, m, func(tx domain.Transaction, events *[]domain.Event) (domain.Task, error) {
		return createTaskWithDependencies(tx, events, scope, in, domain.LocalUser)
	})
}

func assign(tx domain.Transaction, scope domain.Scope, task domain.Task, member domain.ID, p domain.Policy, source domain.ID, kind domain.AuthorityKind, generation int64, priorGrants []domain.ID) (domain.Mandate, domain.Assignment, error) {
	return assignAuthorized(tx, scope, task, member, p, admissionAuthority{source: source, kind: kind, generation: generation, grants: priorGrants})
}

type admissionAuthority struct {
	source     domain.ID
	kind       domain.AuthorityKind
	generation int64
	grants     []domain.ID
	parent     domain.ID
	revising   bool
}

func assignAuthorized(tx domain.Transaction, scope domain.Scope, task domain.Task, member domain.ID, p domain.Policy, auth admissionAuthority) (domain.Mandate, domain.Assignment, error) {
	var a domain.Assignment
	m := domain.Mandate{ID: newID(), Scope: scope, TaskID: task.ID, TaskRevision: task.Revision, AuthorityGeneration: auth.generation,
		AuthorityKind: auth.kind, PolicyRevision: p.Revision, OriginMessageID: auth.source, ParentMandateID: auth.parent, Objective: task.Title, Description: task.Description,
		Acceptance: task.Acceptance, AssigneeMemberID: member, Status: domain.MandateActive, CreatedAt: now()}
	if member != "" {
		worker, err := tx.Member(scope, member)
		if err != nil {
			return m, a, err
		}
		if worker.Status != domain.MemberActive || (worker.TaskID != "" && worker.TaskID != task.ID) {
			return m, a, domain.Forbidden
		}
	}
	if task.WorkspaceWrite && (member == "" || (auth.kind == domain.PolicyAuthority && !policyWriteAllowed(p, member, auth.grants))) {
		return m, a, domain.Forbidden
	}
	if member != "" && (task.WorkspaceWrite || len(auth.grants) > 0) {
		hasWrite := false
		for q := (domain.PageQuery{Limit: 100}); ; {
			page, err := tx.Grants(scope, q)
			if err != nil {
				return m, a, err
			}
			for _, g := range page.Items {
				if !usableGrant(g, member, false) || !slices.Contains(auth.grants, g.ID) {
					continue
				}
				if g.TaskOnly && auth.kind != domain.ExplicitAuthority {
					return m, a, domain.Problem{Code: domain.PreconditionFailed, Message: "项目访问仅限原任务。请先拒收，再在原任务重新尝试，或为新任务单独确认。"}
				}
				if g.GrantInput.Scope == domain.ReadWrite {
					hasWrite = true
				}
				m.GrantIDs = append(m.GrantIDs, g.ID)
			}
			if page.NextCursor == "" {
				break
			}
			q.Before = page.NextCursor
		}
		if len(m.GrantIDs) != len(auth.grants) || (task.WorkspaceWrite && !hasWrite) {
			return m, a, domain.Forbidden
		}
		if !auth.revising && auth.kind != domain.PolicyAuthority && len(m.GrantIDs) > 0 {
			if err := checkDirectoryConstraints(tx, scope, task, task.WorkspaceWrite); err != nil {
				return m, a, err
			}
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
	t, err := createTask(tx, events, notice.Scope, in)
	if err != nil {
		return t, err
	}
	_, a, err := assignAuthorized(tx, notice.Scope, t, in.AssigneeMemberID, p, auth)
	if err != nil {
		return t, err
	}
	return t, seedTask(tx, events, notice.Scope, t, a, notice)
}

func recordMessage(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, actor domain.ID, source domain.SourceKind, content string) (domain.Message, error) {
	m, err := tx.InsertMessage(domain.Message{ID: newID(), Scope: scope, SenderID: actor, SourceKind: source, Content: content, CreatedAt: now()})
	emit(events, domain.EventMessage, scope, m.ID)
	return m, err
}

func recordTaskMessage(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, task, actor domain.ID, source domain.SourceKind, content string) (domain.Message, error) {
	m, err := tx.InsertMessage(domain.Message{ID: newID(), Scope: scope, TaskID: task, SenderID: actor, SourceKind: source, Content: content, CreatedAt: now()})
	if err == nil {
		emit(events, domain.EventMessage, scope, m.ID)
	}
	return m, err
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
		if t.Status != domain.TaskOpen && t.Status != domain.TaskSubmitted {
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
		if len(details.Mandate.GrantIDs) == 1 {
			workers, err := availableWorkers(tx, ts, p, nil)
			if err != nil {
				return err
			}
			choices, err := handoverProjectOptions(tx, ts, p, details, workers)
			if err != nil {
				return err
			}
			if len(choices) > 0 {
				options = append(choices, options[len(options)-1])
			}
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
	if t.Status == domain.TaskAccepted || t.Status == domain.TaskCancelled {
		return t.Task, domain.Conflict
	}
	at := now()
	if t.ActiveAttemptID != "" {
		a, err := tx.Attempt(scope.ProjectID, t.ActiveAttemptID)
		if err != nil {
			return t.Task, err
		}
		if unclaimedAttempt(a) {
			if _, err := cancelUnclaimedAttempt(tx, &a, at); err != nil {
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
	t.Status, t.CancelledAt, t.CancelReason = domain.TaskCancelled, &at, reason
	if err := tx.SaveTask(t.Task); err != nil {
		return t.Task, err
	}
	emit(events, domain.EventTask, scope, t.ID)
	return t.Task, releaseTaskTeam(tx, events, scope, t.ID)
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
		active, err := tx.ActiveTurns()
		if err != nil {
			return result, err
		}
		at := now()
		for _, turn := range active {
			if turn.ProjectID != scope.ProjectID || turn.ChannelID != scope.ChannelID {
				continue
			}
			w, err := tx.Wakeup(turn.WakeupID)
			if err != nil {
				return result, err
			}
			if w.TaskID != id || turn.State == domain.RunUnknown || turn.State == domain.RunCancelRequested {
				continue
			}
			turn.State, turn.CancelRequestedAt, turn.UpdatedAt = domain.RunCancelRequested, &at, at
			if err := tx.UpdateTurn(turn, turn.ClaimToken); err != nil {
				return result, err
			}
			if err := updateAttempt(tx, turn); err != nil {
				return result, err
			}
			emit(events, domain.EventTurn, turn.Scope, turn.ID)
			signals = append(signals, turn)
		}
		return result, nil
	})
	if err == nil {
		s.signalCancellation(ctx, signals)
	}
	return out, err
}

func (s *Service) RebindDependency(ctx context.Context, scope domain.Scope, id, dep domain.ID, pin domain.DependencyPin, m domain.Mutation) (domain.Dependency, error) {
	return mutateScope(ctx, s, "rebind:"+string(id)+":"+string(dep), domain.LocalUser, scope, m, func(tx domain.Transaction, events *[]domain.Event) (domain.Dependency, error) {
		return rebind(tx, events, scope, id, dep, pin)
	})
}

func rebind(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, id, dep domain.ID, pin domain.DependencyPin) (domain.Dependency, error) {
	var out domain.Dependency
	t, err := tx.Task(scope, id)
	if err != nil {
		return out, err
	}
	if t.Status != domain.TaskOpen && t.Status != domain.TaskHandoverPending {
		return out, domain.Conflict
	}
	for _, d := range t.Pins {
		if d.DependencyTaskID == dep {
			out = d
			break
		}
	}
	if out.TaskID == "" {
		return out, domain.NotFound
	}
	if out.SourceLossReceipt != "" {
		return out, dependencySourceDeleted
	}
	previous := out.Pin
	out.Pin = &pin
	source := out.SourceChannel.Scope()
	submission, err := loadPinSubmission(tx, out)
	if err != nil {
		return out, err
	}
	upstream, err := tx.Task(source, submission.TaskID)
	if err != nil {
		return out, err
	}
	if submission.TaskID != dep {
		if previous == nil && out.SourceChannel.Crosses(scope) {
			return out, domain.PreconditionFailed
		}
		if !slices.ContainsFunc(upstream.Lineage, func(link domain.TaskLineage) bool {
			if link.ChildTaskID != submission.TaskID || link.ParentTaskID != dep {
				return false
			}
			if previous == nil {
				return link.Kind == "repair"
			}
			return link.ParentSubmissionID == previous.SubmissionID
		}) {
			return out, domain.PreconditionFailed
		}
		out.DependencyTaskID = submission.TaskID
	}
	at := now()
	out.ReboundFromVersionID = ""
	if previous != nil {
		out.ReboundFromVersionID = previous.VersionID
	}
	out.ReboundAt = &at
	if err := checkPin(out, submission); err != nil {
		return out, err
	}
	readiness := dependencyReadiness{tx: tx}
	if err := readiness.checkSubmission(source, out.ReadyWhen, submission, upstream); err != nil {
		return out, err
	}
	if t.ActiveAttemptID != "" && (previous == nil || *previous != pin) {
		attempt, err := tx.Attempt(scope.ProjectID, t.ActiveAttemptID)
		if err != nil {
			return out, err
		}
		if !scheduler.Active(attempt.State) {
			t.ActiveAttemptID = ""
			if err := tx.SaveTask(t.Task); err != nil {
				return out, err
			}
		} else if attempt.TurnID != "" {
			return out, domain.Conflict
		}
	}
	emit(events, domain.EventTask, scope, id)
	return out, tx.RebindDependency(scope, dep, out)
}

func loadPinSubmission(tx domain.Reader, dep domain.Dependency) (domain.Submission, error) {
	pin := dep.Pin
	if pin.SubmissionID == "" || pin.TaskRevision < 1 || (pin.ArtifactID == "") != (pin.VersionID == "") ||
		(dep.CrossScopeAuthorizedBy != "" && pin.VersionID == "") {
		return domain.Submission{}, domain.Invalid
	}
	return tx.Submission(dep.SourceChannel.Scope(), pin.SubmissionID)
}

func checkPin(dep domain.Dependency, sub domain.Submission) error {
	pin := dep.Pin
	if sub.TaskID != dep.DependencyTaskID || sub.TaskRevision != pin.TaskRevision {
		return domain.PreconditionFailed
	}
	if pin.VersionID == "" && len(sub.Artifacts) == 0 || slices.Contains(sub.Artifacts, pin.ArtifactRef) {
		return nil
	}
	return domain.PreconditionFailed
}

type dependencyReadiness struct {
	tx      domain.Reader
	checked map[domain.ID]bool
}

var dependencySourceDeleted = domain.Problem{Code: domain.Conflict, Message: "任务依赖的来源已永久删除，请取消此任务并重新选择有效依赖"}

func requireCurrentDependencies(tx domain.Reader, task domain.TaskDetails) error {
	readiness := dependencyReadiness{tx: tx}
	err := readiness.checkPins(task)
	if !errors.Is(err, domain.Conflict) {
		return err
	}
	if errors.Is(err, dependencySourceDeleted) {
		message := dependencySourceDeleted.Message
		if task.Status == domain.TaskSubmitted {
			message = "任务依赖的来源已永久删除，请先拒收当前提交，再取消任务"
		}
		return domain.Problem{Code: domain.PreconditionFailed, Message: message}
	}
	message := "任务依赖已失效，请改绑后重新执行"
	if task.Status == domain.TaskSubmitted {
		message = "任务依赖已失效，请先拒收当前提交，再改绑后重新执行"
	}
	return domain.Problem{Code: domain.PreconditionFailed, Message: message}
}

func readyDependencies(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, task domain.TaskDetails, member domain.ID) error {
	readiness := dependencyReadiness{tx: tx}
	var shared []domain.ArtifactRef
	for _, dep := range task.Pins {
		pin, err := readiness.readyPin(dep)
		if err != nil {
			return err
		}
		if dep.Pin == nil {
			dep.Pin = pin
			if err := tx.PinDependency(scope, dep); err != nil {
				return err
			}
			emit(events, domain.EventTask, scope, task.ID)
		}
		if dep.SourceChannel.Crosses(scope) && !slices.Contains(shared, pin.ArtifactRef) {
			shared = append(shared, pin.ArtifactRef)
		}
	}
	grants, err := tx.ArtifactReadReferences(scope, member, shared)
	if err != nil {
		return err
	}
	if len(grants) != len(shared) {
		return domain.Forbidden
	}
	return nil
}

func (r *dependencyReadiness) readyPin(dep domain.Dependency) (*domain.DependencyPin, error) {
	if dep.SourceLossReceipt != "" {
		return nil, dependencySourceDeleted
	}
	source := dep.SourceChannel.Scope()
	upstream, err := r.tx.Task(source, dep.DependencyTaskID)
	if err != nil {
		return nil, err
	}
	if dep.Pin != nil {
		sub, err := loadPinSubmission(r.tx, dep)
		if err != nil {
			return nil, err
		}
		if err := checkPin(dep, sub); err != nil {
			return nil, err
		}
		return dep.Pin, r.checkSubmission(source, dep.ReadyWhen, sub, upstream)
	}
	if upstream.CurrentSubmissionID == "" || upstream.Status == domain.TaskCancelled {
		return nil, domain.Conflict
	}
	sub, err := r.tx.Submission(source, upstream.CurrentSubmissionID)
	if err != nil {
		return nil, err
	}
	if err := r.checkSubmission(source, dep.ReadyWhen, sub, upstream); err != nil {
		return nil, err
	}
	if len(sub.Artifacts) > 1 {
		return nil, domain.Conflict
	}
	pin := domain.DependencyPin{SubmissionID: sub.ID, TaskRevision: sub.TaskRevision}
	if len(sub.Artifacts) == 1 {
		pin.ArtifactRef = sub.Artifacts[0]
	}
	return &pin, nil
}

func (r *dependencyReadiness) checkSubmission(source domain.Scope, condition domain.DependencyCondition, sub domain.Submission, upstream domain.TaskDetails) error {
	switch condition {
	case domain.DependencySubmitted, domain.DependencyVerified:
		if upstream.Status == domain.TaskCancelled || upstream.Revision != sub.TaskRevision || upstream.CurrentSubmissionID != sub.ID {
			return domain.Conflict
		}
		if condition == domain.DependencyVerified {
			passed, err := hasPassingVerification(r.tx, source, sub, upstream)
			if err != nil {
				return err
			}
			if !passed {
				return domain.Conflict
			}
		}
		return r.checkPins(upstream)
	case domain.DependencyAccepted:
		for q := (domain.PageQuery{Limit: 100}); ; {
			p, err := r.tx.Reviews(source, sub.TaskID, q)
			if err != nil {
				return err
			}
			for _, r := range p.Items {
				if r.SubmissionID == sub.ID && r.Outcome == domain.ReviewAccepted && r.ReviewedBy == domain.LocalUser {
					return nil
				}
			}
			if p.NextCursor == "" {
				break
			}
			q.Before = p.NextCursor
		}
	}
	return domain.Conflict
}

func (r *dependencyReadiness) checkPins(task domain.TaskDetails) error {
	if task.Status == domain.TaskAccepted || len(task.Pins) == 0 {
		return nil
	}
	if ready, seen := r.checked[task.ID]; seen {
		if ready {
			return nil
		}
		return domain.Conflict
	}
	if r.checked == nil {
		r.checked = make(map[domain.ID]bool)
	}
	r.checked[task.ID] = false
	for _, dep := range task.Pins {
		if dep.Pin == nil {
			return domain.Conflict
		}
		if _, err := r.readyPin(dep); err != nil {
			return err
		}
	}
	r.checked[task.ID] = true
	return nil
}

func (s *Service) AddWorkInput(ctx context.Context, scope domain.Scope, id domain.ID, in domain.WorkInput, m domain.Mutation) (domain.TaskWorkInput, error) {
	return mutateScope(ctx, s, "add_work_input:"+string(id), domain.LocalUser, scope, m, func(tx domain.Transaction, events *[]domain.Event) (domain.TaskWorkInput, error) {
		return addWorkInput(tx, events, scope, id, in, domain.Message{})
	})
}

func addWorkInput(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, id domain.ID, in domain.WorkInput, source domain.Message) (domain.TaskWorkInput, error) {
	var w domain.TaskWorkInput
	t, err := tx.Task(scope, id)
	if err != nil {
		return w, err
	}
	if (t.Status != domain.TaskOpen && t.Status != domain.TaskSubmitted) || t.Mandate == nil || t.Assignment == nil ||
		t.Assignment.Status != domain.AssignmentActive || t.Assignment.MandateID != t.Mandate.ID {
		return w, domain.Conflict
	}
	p, err := currentTaskAuthority(tx, scope, t, false)
	if err != nil {
		return w, err
	}
	if source.ID == "" {
		source, err = recordMessage(tx, events, scope, domain.LocalUser, domain.SourceUser, in.Content)
		if err != nil {
			return w, err
		}
	}
	if !localRouteTextInScope(scope, source) || source.Content != in.Content {
		return w, domain.Forbidden
	}
	if err := linkTaskMessage(tx, scope, id, source.ID, domain.LocalUser, "task_input"); err != nil {
		return w, err
	}
	if source.ReplyToMessageID != "" {
		quoted, err := tx.Message(scope, source.ReplyToMessageID)
		if err != nil {
			return w, err
		}
		if localRouteTextInScope(scope, quoted) {
			if err := linkTaskMessage(tx, scope, id, quoted.ID, domain.LocalUser, "linked_user_message"); err != nil {
				return w, err
			}
		}
	}
	w = domain.TaskWorkInput{ID: newID(), Scope: scope, Content: in.Content, TaskID: id, TaskRevision: t.Revision, AssignmentID: t.Assignment.ID,
		MandateID: t.Mandate.ID, WorkerMemberID: t.Assignment.MemberID, SourceMessageID: source.ID, Status: "pending", CreatedAt: now()}
	if in.Constraint == "" && (in.ConstraintMode != "" || in.DirectoryLimit != "") {
		return w, domain.Invalid
	}
	if in.ConstraintMode == "" {
		in.ConstraintMode = domain.AppendWorkConstraint
	}
	if in.ConstraintMode != domain.AppendWorkConstraint && in.ConstraintMode != domain.ReplaceWorkConstraint {
		return w, domain.Invalid
	}
	if in.DirectoryLimit == "" {
		in.DirectoryLimit = domain.WorkNoDirectory
	}
	if !validWorkDirectoryLimit(in.DirectoryLimit) {
		return w, domain.Invalid
	}
	previousSubmission := t.CurrentSubmissionID
	if in.Constraint != "" {
		in.DirectoryLimit = stricterDirectoryLimit(in.DirectoryLimit, explicitDirectoryLimit(source.Content))
		in.DirectoryLimit = stricterDirectoryLimit(in.DirectoryLimit, explicitDirectoryLimit(in.Constraint))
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
		t.ActiveAttemptID, t.CurrentSubmissionID, t.Status = "", "", domain.TaskOpen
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
		if err := tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: scope, ActorID: domain.Platform, Type: "work_input_directory_limit",
			EntityType: "message", EntityID: source.ID, Payload: auditPayload(struct {
				Limit domain.WorkDirectoryLimit `json:"directory_limit"`
			}{in.DirectoryLimit}), CreatedAt: now()}); err != nil {
			return w, err
		}
	}
	if in.Constraint != "" {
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
			generation: t.Mandate.AuthorityGeneration + 1, grants: t.Mandate.GrantIDs, parent: t.Mandate.ParentMandateID, revising: true}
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
		if previousSubmission != "" {
			if err := tx.InsertConstraintImpact(scope, domain.ConstraintImpact{ID: newID(), InputID: w.ID, TaskID: id, SourceTaskID: id,
				TaskRevision: t.Revision, Kind: "stale_submission", RefID: previousSubmission, CreatedAt: now()}); err != nil {
				return w, err
			}
		}
		notice, err := recordTaskMessage(tx, events, scope, id, domain.Platform, domain.SourcePlatform, "任务约束已更新，旧版本计划与验证需要重新确认")
		if err != nil {
			return w, err
		}
		if err := tx.InsertConstraintImpact(scope, domain.ConstraintImpact{ID: newID(), InputID: w.ID, TaskID: id, SourceTaskID: id,
			TaskRevision: t.Revision, Kind: "constraint_confirmed", RefID: w.ID, NoticeMessageID: notice.ID, CreatedAt: now()}); err != nil {
			return w, err
		}
		if err := recordDependencyImpacts(tx, events, w); err != nil {
			return w, err
		}
	}
	_, err = enqueue(tx, events, source, t.Assignment.MemberID, domain.Wakeup{Reason: "task_input", TaskID: id, AssignmentID: t.Assignment.ID})
	emit(events, domain.EventTask, scope, id)
	return w, err
}

func recordDependencyImpacts(tx domain.Transaction, events *[]domain.Event, input domain.TaskWorkInput) error {
	affected, err := tx.AffectedTaskPins(input.Scope, input.TaskID, input.TaskRevision)
	if err != nil {
		return err
	}
	for _, downstream := range affected {
		scope := downstream.Scope
		notice, err := recordTaskMessage(tx, events, scope, downstream.TaskID, domain.Platform, domain.SourcePlatform, "上游任务约束已更新，钉选的提交需要重新确认")
		if err != nil {
			return err
		}
		impact := domain.ConstraintImpact{ID: newID(), InputID: input.ID, TaskID: downstream.TaskID,
			SourceTaskID: downstream.SourceTaskID, TaskRevision: downstream.TaskRevision, Kind: "stale_pinned_dependency",
			RefID: downstream.RefID, NoticeMessageID: notice.ID, AffectedSubmissionID: downstream.CurrentSubmissionID, CreatedAt: now()}
		if err := tx.InsertConstraintImpact(scope, impact); err != nil {
			return err
		}
		if downstream.CurrentSubmissionID != "" {
			task, err := tx.Task(scope, downstream.TaskID)
			if err != nil {
				return err
			}
			task.CurrentSubmissionID = ""
			if task.Status == domain.TaskSubmitted {
				task.Status = domain.TaskOpen
			}
			if err := tx.SaveTask(task.Task); err != nil {
				return err
			}
		}
		emit(events, domain.EventTask, scope, downstream.TaskID)
	}
	return nil
}
