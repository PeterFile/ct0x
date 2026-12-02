package platform

import (
	"context"
	"slices"
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

func createTask(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, in domain.TaskInput) (domain.Task, error) {
	if strings.TrimSpace(in.Title) == "" || strings.TrimSpace(in.Acceptance) == "" {
		return domain.Task{}, domain.Invalid
	}
	scope, err := threadScope(tx, scope, in.ThreadID)
	if err != nil {
		return domain.Task{}, err
	}
	in.ThreadID = scope.ThreadID
	if in.Kind == "" {
		in.Kind = domain.GeneralTask
	}
	t := domain.Task{ID: newID(), ProjectID: scope.ProjectID, ChannelID: scope.ChannelID, TaskInput: in, Status: domain.TaskOpen, Revision: 1, CreatedAt: now()}
	if err := tx.SaveTask(t); err != nil {
		return t, err
	}
	if err := tx.LinkTask(scope, t.ID, t.CreatedAt); err != nil {
		return t, err
	}
	for _, in := range in.Dependencies {
		if in.ReadyWhen == "" {
			in.ReadyWhen = domain.DependencyAccepted
		}
		if err := tx.SaveDependency(scope, domain.Dependency{DependencyInput: in, TaskID: t.ID, CreatedAt: t.CreatedAt}); err != nil {
			return t, err
		}
	}
	emit(events, domain.EventTask, scope, t.ID)
	return t, nil
}

func (s *Service) CreateTask(ctx context.Context, scope domain.Scope, in domain.TaskInput, m domain.Mutation) (domain.Task, error) {
	return mutate(ctx, s, "create_task", domain.LocalUser, scopeID(scope), m, func(tx domain.Transaction, events *[]domain.Event) (domain.Task, error) {
		return createTask(tx, events, scope, in)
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
	writeAllowed := auth.kind != domain.PolicyAuthority || policyWriteAllowed(p, member, auth.grants)
	if task.WorkspaceWrite && (!writeAllowed || member == "") {
		return m, a, domain.Forbidden
	}
	if member != "" && (task.WorkspaceWrite || len(auth.grants) > 0 || (auth.grants == nil && p.Tier != domain.ChatOnly)) {
		hasWrite := false
		for q := (domain.PageQuery{Limit: 100}); ; {
			page, err := tx.Grants(scope, q)
			if err != nil {
				return m, a, err
			}
			for _, g := range page.Items {
				if !usableGrant(g, member, false) || ((auth.kind == domain.RepairAuthority || auth.grants != nil) && !slices.Contains(auth.grants, g.ID)) {
					continue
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
		if task.WorkspaceWrite && !hasWrite {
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

func freezeAssignedTasks(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, member domain.Member) error {
	tasks, err := tx.TasksByAssignee(domain.Scope{ProjectID: scope.ProjectID, ChannelID: scope.ChannelID}, member.ID)
	if err != nil {
		return err
	}
	for _, t := range tasks {
		if t.Status != domain.TaskOpen && t.Status != domain.TaskSubmitted {
			continue
		}
		ts := domain.Scope{ProjectID: t.ProjectID, ChannelID: t.ChannelID, ThreadID: t.ThreadID}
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
		m, err := recordMessage(tx, events, ts, domain.Platform, domain.SourcePlatform, "成员已退出，任务等待交接")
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
	if t.Status == domain.TaskAccepted || t.Status == domain.TaskCancelled {
		return t.Task, domain.Conflict
	}
	at := now()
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
	emit(events, domain.EventTask, scope, t.ID)
	return t.Task, tx.SaveTask(t.Task)
}

func (s *Service) CancelTask(ctx context.Context, scope domain.Scope, id domain.ID, reason string, m domain.Mutation) (domain.Task, error) {
	var signals []domain.Turn
	out, err := mutate(ctx, s, "cancel_task:"+string(id), domain.LocalUser, scopeID(scope), m, func(tx domain.Transaction, events *[]domain.Event) (domain.Task, error) {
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
			if turn.Process.PID > 1 {
				signals = append(signals, turn)
			}
		}
		return result, nil
	})
	if err == nil && len(signals) != 0 {
		signalCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		for _, turn := range signals {
			_ = s.provider.Cancel(signalCtx, turn.Process, turn.ClaimToken)
		}
	}
	return out, err
}

func (s *Service) RebindDependency(ctx context.Context, scope domain.Scope, id, dep domain.ID, pin domain.DependencyPin, m domain.Mutation) (domain.Dependency, error) {
	return mutate(ctx, s, "rebind:"+string(id)+":"+string(dep), domain.LocalUser, scopeID(scope), m, func(tx domain.Transaction, events *[]domain.Event) (domain.Dependency, error) {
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
	if out.TaskID == "" || out.Pin == nil {
		return out, domain.NotFound
	}
	channel := domain.Scope{ProjectID: scope.ProjectID, ChannelID: scope.ChannelID}
	submission, err := tx.Submission(channel, pin.SubmissionID)
	if err != nil {
		return out, err
	}
	if submission.TaskID != dep {
		repair, err := tx.Task(channel, submission.TaskID)
		if err != nil {
			return out, err
		}
		if !slices.ContainsFunc(repair.Lineage, func(link domain.TaskLineage) bool {
			return link.ChildTaskID == submission.TaskID && link.ParentTaskID == dep && link.ParentSubmissionID == out.Pin.SubmissionID
		}) {
			return out, domain.PreconditionFailed
		}
		out.DependencyTaskID = submission.TaskID
	}
	at := now()
	out.ReboundFromVersionID, out.ReboundAt, out.Pin = out.Pin.VersionID, &at, &pin
	if err := pinnedSubmissionReady(tx, channel, out, submission); err != nil {
		return out, err
	}
	emit(events, domain.EventTask, scope, id)
	return out, tx.RebindDependency(scope, dep, out)
}

func pinReady(tx domain.Reader, scope domain.Scope, dep domain.Dependency) error {
	if dep.Pin == nil {
		return domain.Conflict
	}
	ch := domain.Scope{ProjectID: scope.ProjectID, ChannelID: scope.ChannelID}
	sub, err := tx.Submission(ch, dep.Pin.SubmissionID)
	if err != nil {
		return err
	}
	return pinnedSubmissionReady(tx, ch, dep, sub)
}

func pinnedSubmissionReady(tx domain.Reader, ch domain.Scope, dep domain.Dependency, sub domain.Submission) error {
	if sub.TaskID != dep.DependencyTaskID || sub.TaskRevision != dep.Pin.TaskRevision || !slices.Contains(sub.Artifacts, dep.Pin.ArtifactRef) {
		return domain.PreconditionFailed
	}
	q := domain.PageQuery{Limit: 100}
	switch dep.ReadyWhen {
	case domain.DependencySubmitted:
		return nil
	case domain.DependencyAccepted:
		for {
			p, err := tx.Reviews(ch, sub.TaskID, q)
			if err != nil {
				return err
			}
			for _, r := range p.Items {
				if r.SubmissionID == sub.ID && r.Outcome == domain.ReviewAccepted {
					return nil
				}
			}
			if p.NextCursor == "" {
				break
			}
			q.Before = p.NextCursor
		}
	case domain.DependencyVerified:
		upstream, err := tx.Task(ch, sub.TaskID)
		if err != nil {
			return err
		}
		passed, err := hasPassingVerification(tx, ch, sub, upstream.VerificationRequired)
		if err != nil || passed {
			return err
		}
	}
	return domain.Conflict
}

func (s *Service) AddWorkInput(ctx context.Context, scope domain.Scope, id domain.ID, in domain.WorkInput, m domain.Mutation) (domain.TaskWorkInput, error) {
	return mutate(ctx, s, "add_work_input:"+string(id), domain.LocalUser, scopeID(scope), m, func(tx domain.Transaction, events *[]domain.Event) (domain.TaskWorkInput, error) {
		return addWorkInput(tx, events, scope, id, in, domain.Message{})
	})
}

func addWorkInput(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, id domain.ID, in domain.WorkInput, source domain.Message) (domain.TaskWorkInput, error) {
	var w domain.TaskWorkInput
	t, err := tx.Task(scope, id)
	if err != nil {
		return w, err
	}
	if (t.Status != domain.TaskOpen && t.Status != domain.TaskSubmitted) || t.Mandate == nil || t.Assignment == nil {
		return w, domain.Conflict
	}
	if in.ThreadID == "" && scope.ThreadID == "" {
		in.ThreadID = t.ThreadID
	}
	scope, err = threadScope(tx, scope, in.ThreadID)
	if err != nil {
		return w, err
	}
	if source.ID == "" {
		source, err = recordMessage(tx, events, scope, domain.LocalUser, domain.SourceUser, in.Content)
		if err != nil {
			return w, err
		}
	}
	w = domain.TaskWorkInput{ID: newID(), Scope: scope, Content: in.Content, TaskID: id, TaskRevision: t.Revision, AssignmentID: t.Assignment.ID,
		MandateID: t.Mandate.ID, WorkerMemberID: t.Assignment.MemberID, SourceMessageID: source.ID, Status: "pending", CreatedAt: now()}
	if in.Constraint != "" {
		if len(in.Constraint) > 1024 {
			return w, domain.Problem{Code: domain.Invalid, Message: "约束超过 1024 字节"}
		}
		facts, err := tx.ThreadState(scope, id)
		if err != nil {
			return w, err
		}
		var revision int64 = 1
		for _, old := range facts {
			revision = max(revision, old.Revision+1)
			if old.Kind == domain.ThreadConstraint {
				w.BeforeRevision, w.BeforeConstraint = old.Revision, old.Content
			}
		}
		w.AfterRevision, w.Constraint = w.BeforeRevision+1, in.Constraint
		t.Revision++
		w.TaskRevision = t.Revision
		for _, old := range facts {
			if old.Kind == domain.ThreadConstraint {
				continue
			}
			old.TaskRevision = t.Revision
			if err := tx.InsertThreadFact(old); err != nil {
				return w, err
			}
		}
		if err := tx.InsertThreadFact(domain.ThreadFact{Scope: scope, TaskID: id, TaskRevision: t.Revision, Revision: revision,
			Kind: domain.ThreadConstraint, Content: in.Constraint, SourceMessageID: source.ID, SourceSequence: source.Sequence, ConfirmedAt: now(), Slot: 1}); err != nil {
			return w, err
		}
	}
	if err := tx.InsertWorkInput(w); err != nil {
		return w, err
	}
	if in.Constraint != "" {
		if old := t.CurrentSubmissionID; old != "" {
			if err := tx.InsertConstraintImpact(scope, domain.ConstraintImpact{ID: newID(), InputID: w.ID, TaskID: id, SourceTaskID: id,
				TaskRevision: t.Revision, Kind: "stale_submission", RefID: old, CreatedAt: now()}); err != nil {
				return w, err
			}
		}
		notice, err := recordMessage(tx, events, scope, domain.Platform, domain.SourcePlatform, "任务约束已更新，旧版本计划与验证需要重新确认")
		if err != nil {
			return w, err
		}
		if err := tx.InsertConstraintImpact(scope, domain.ConstraintImpact{ID: newID(), InputID: w.ID, TaskID: id, SourceTaskID: id,
			TaskRevision: t.Revision, Kind: "constraint_confirmed", RefID: w.ID, NoticeMessageID: notice.ID, CreatedAt: now()}); err != nil {
			return w, err
		}
		ch := domain.Scope{ProjectID: scope.ProjectID, ChannelID: scope.ChannelID}
		for q := (domain.PageQuery{Limit: 100}); ; {
			page, err := tx.Tasks(ch, q)
			if err != nil {
				return w, err
			}
			for _, downstream := range page.Items {
				if downstream.ID == t.ID || downstream.Status == domain.TaskAccepted || downstream.Status == domain.TaskCancelled {
					continue
				}
				detail, err := tx.Task(ch, downstream.ID)
				if err != nil {
					return w, err
				}
				for _, dep := range detail.Pins {
					if dep.DependencyTaskID != t.ID || dep.Pin == nil || dep.Pin.TaskRevision == t.Revision {
						continue
					}
					impact := domain.ConstraintImpact{ID: newID(), InputID: w.ID, TaskID: downstream.ID, SourceTaskID: t.ID, TaskRevision: downstream.Revision,
						Kind: "stale_pinned_dependency", RefID: dep.Pin.VersionID, AffectedSubmissionID: downstream.CurrentSubmissionID, CreatedAt: now()}
					if err := tx.InsertConstraintImpact(ch, impact); err != nil {
						return w, err
					}
					emit(events, domain.EventTask, domain.Scope{ProjectID: ch.ProjectID, ChannelID: ch.ChannelID, ThreadID: downstream.ThreadID}, downstream.ID)
				}
			}
			if page.NextCursor == "" {
				break
			}
			q.Before = page.NextCursor
		}
		t.ActiveAttemptID, t.CurrentSubmissionID, t.Status = "", "", domain.TaskOpen
		if err := tx.SaveTask(t.Task); err != nil {
			return w, err
		}
	}
	if err := tx.LinkTask(scope, id, now()); err != nil {
		return w, err
	}
	_, err = enqueue(tx, events, source, t.Assignment.MemberID, domain.Wakeup{Reason: "task_input", TaskID: id, AssignmentID: t.Assignment.ID})
	emit(events, domain.EventTask, scope, id)
	return w, err
}
