package platform

import (
	"errors"
	"slices"
	"strings"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func splitTask(tx domain.Transaction, events *[]domain.Event, a access, in domain.TaskInput) (domain.Task, error) {
	parent, scope := a.task, a.turn.Scope
	m := parent.Mandate
	if a.attempt.ID == "" || parent.Status != domain.TaskOpen || m.Scope != scope || m.ParentMandateID != "" {
		return domain.Task{}, domain.Forbidden
	}
	p, err := policy(tx, scope)
	if err != nil {
		return domain.Task{}, err
	}
	if !p.Enabled || !p.AllowPreparation || !policyWorkerAllowed(p, a.member.ID) {
		return domain.Task{}, domain.Forbidden
	}
	if parent.Revision != m.TaskRevision || p.Revision != m.PolicyRevision {
		return domain.Task{}, domain.PreconditionFailed
	}
	active, err := tx.ActiveTopicTasks(scope)
	if err != nil {
		return domain.Task{}, err
	}
	if len(active) >= admissionLimit(p) {
		return domain.Task{}, domain.Problem{Code: domain.Conflict, Message: "当前话题已达到任务准入上限"}
	}
	if _, err := taskGrants(tx, scope, parent, a.member.ID); err != nil {
		return domain.Task{}, err
	}
	grants := []domain.ID{}
	if readPreparationAllowed(p) {
		grants = append(grants, m.GrantIDs...)
	}
	in.ThreadID = scope.ThreadID
	in.AssigneeMemberID = a.member.ID
	in.VerificationRequired = parent.VerificationRequired
	notice, err := recordMessage(tx, events, scope, a.member.ID, domain.SourceMember,
		preparationNoticeText(in.Title, in.Description, in.Acceptance))
	if err != nil {
		return domain.Task{}, err
	}
	if err := recordTaskTextSources(tx, notice, domain.TaskTextSources{PreparationDescription: in.Description}); err != nil {
		return domain.Task{}, err
	}
	child, err := admitTask(tx, events, p, in, notice, admissionAuthority{source: notice.ID, kind: domain.PolicyAuthority,
		generation: 1, grants: grants, parent: m.ID})
	if err != nil {
		return child, err
	}
	facts, err := tx.ThreadState(scope, parent.ID)
	if err != nil {
		return child, err
	}
	revision := int64(1)
	for _, fact := range slices.Backward(facts) {
		if fact.Kind != domain.ThreadConstraint || fact.TaskRevision != parent.Revision {
			continue
		}
		revision = max(revision+1, fact.Revision)
		fact.TaskID, fact.TaskRevision, fact.Revision = child.ID, child.Revision, revision
		if err := tx.InsertThreadFact(fact); err != nil {
			return child, err
		}
	}
	return child, nil
}

func preparationNoticeText(title, description, acceptance string) string {
	text := "准备子任务：" + title
	if description != "" {
		text += "\n准备事项：" + description
	}
	return text + "\n验收条件：" + acceptance
}

func preparationGoal(r domain.Reader, scope domain.Scope, child taskPromptText) (string, error) {
	parent, err := r.Task(scope, child.parentTaskID)
	if err != nil {
		return "", err
	}
	text, err := loadTaskPromptText(r, scope, parent)
	if err != nil {
		return "", err
	}
	lines := []string{child.Title}
	if text.Title != "" {
		lines = append(lines, "父任务目标："+text.Title)
	}
	if text.Description != "" {
		lines = append(lines, "父任务要求："+text.Description)
	}
	if text.AcceptanceSourceID != "" {
		lines = append(lines, "父任务验收："+text.Acceptance)
	}
	return strings.Join(lines, "\n"), nil
}

func investigationTrigger(r domain.Reader, turn domain.Turn) (domain.Message, error) {
	delivery, err := r.Delivery(turn.Scope, turn.DeliveryID)
	if err != nil {
		return domain.Message{}, err
	}
	trigger, err := r.Message(turn.Scope, delivery.MessageID)
	if err != nil || trigger.SourceKind != domain.SourceMember {
		return trigger, err
	}
	discussion, err := r.Discussion(turn.Scope, trigger.ID)
	if errors.Is(err, domain.NotFound) {
		return trigger, nil
	}
	if err != nil || discussion.TriggerMessageID == "" {
		return trigger, err
	}
	return r.Message(turn.Scope, discussion.TriggerMessageID)
}

func admitInvestigation(tx domain.Transaction, events *[]domain.Event, turn domain.Turn, source domain.Message) (*domain.Task, error) {
	return evaluateInvestigation(tx, events, turn, source, nil)
}

func evaluateInvestigation(tx domain.Transaction, events *[]domain.Event, turn domain.Turn, source domain.Message, pending *domain.DispatchIntent) (*domain.Task, error) {
	if source.SourceKind != domain.SourceMember || source.SenderID != turn.MemberID || source.Scope != turn.Scope || turn.CancelRequestedAt != nil {
		return nil, nil
	}
	p, err := policy(tx, source.Scope)
	if err != nil {
		return nil, err
	}
	rule := p.Investigation
	if rule == nil || !readPreparationAllowed(p) || !policyWorkerAllowed(p, rule.MemberID) {
		return nil, nil
	}
	index := slices.IndexFunc(rule.Keywords, func(keyword string) bool {
		return strings.Contains(source.Content, strings.TrimSpace(keyword))
	})
	if index < 0 {
		return nil, nil
	}
	reporter, err := tx.Member(turn.Scope, turn.MemberID)
	if errors.Is(err, domain.NotFound) {
		return nil, nil
	}
	if err != nil || reporter.Status != domain.MemberActive || reporter.TaskID != "" {
		return nil, err
	}
	trigger, err := investigationTrigger(tx, turn)
	if errors.Is(err, domain.NotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	route, hasRoute, err := messageRouteProposal(tx, trigger)
	if err != nil {
		return nil, err
	}
	if !hasRoute || route.Intent == routeproposal.DiscussOnly || route.Intent == routeproposal.HoldWork ||
		route.Intent == routeproposal.Clarify || route.Workspace.Limit == routeproposal.NoAccess {
		return nil, nil
	}
	var expectedDirectory *routedDirectory
	if len(rule.ReadGrantIDs) > 0 && route.Workspace.Need != routeproposal.NoWorkspaceNeed {
		exact, err := checkedRouteDirectory(tx, source.Scope, trigger, false)
		if errors.Is(err, domain.PreconditionFailed) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		expectedDirectory = &exact
	}
	worker, err := tx.Member(source.Scope, rule.MemberID)
	if errors.Is(err, domain.NotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if worker.Status != domain.MemberActive || worker.TaskID != "" {
		return nil, nil
	}
	grants := []domain.ID{}
	for _, id := range rule.ReadGrantIDs {
		g, err := tx.Grant(source.Scope, id)
		if err != nil && !errors.Is(err, domain.NotFound) {
			return nil, err
		}
		if !usableGrant(g, worker.ID, false) {
			return nil, nil
		}
		if expectedDirectory == nil || expectedDirectory.matches(g) {
			grants = append(grants, g.ID)
		}
	}
	if len(rule.ReadGrantIDs) > 0 && len(grants) != 1 {
		return nil, nil
	}
	if pending != nil && (pending.Investigation.PolicyID != p.ID || pending.Investigation.KeywordIndex != index) {
		return nil, nil
	}
	blocked, err := tx.InvestigationSourceBlocked(source.Scope, source.ID, trigger)
	if err != nil || blocked {
		return nil, err
	}
	if len(grants) > 0 {
		reason, err := threadDirectoryRestriction(tx, source.Scope, false)
		if err != nil || reason != "" {
			return nil, err
		}
	}
	title := "只读调查：" + strings.TrimSpace(rule.Keywords[index])
	active, err := tx.ActiveTopicTasks(source.Scope)
	if err != nil || slices.ContainsFunc(active, func(t domain.Task) bool { return t.Title == title }) {
		return nil, err
	}
	intent := domain.DispatchIntent{Sequence: source.Sequence, SourceID: source.ID, MessageID: source.ID, Scope: source.Scope,
		State: "pending", CreatedAt: source.CreatedAt,
		Investigation: &domain.InvestigationDispatch{TurnID: turn.ID, PolicyID: p.ID, KeywordIndex: index}}
	earlier, duplicate, err := tx.EarlierInvestigations(intent)
	if err != nil || duplicate {
		return nil, err
	}
	if len(active) >= admissionLimit(p) || earlier {
		if pending != nil {
			return nil, domain.Unavailable
		}
		return nil, tx.SaveDispatch(intent)
	}
	const acceptance = "提交调查发现、证据来源和仍需核实的问题"
	quote := []rune(source.Content)
	notice, err := tx.InsertMessage(domain.Message{ID: newID(), Scope: source.Scope, SenderID: domain.Platform, SourceKind: domain.SourcePlatform,
		Content: title + "\n" + acceptance, ReplyToMessageID: source.ID, QuoteExcerpt: string(quote[:min(len(quote), 240)]),
		QuotedSourceKind: source.SourceKind, CreatedAt: now()})
	if err != nil {
		return nil, err
	}
	emit(events, domain.EventMessage, notice.Scope, notice.ID)
	in := domain.TaskInput{Title: title, Description: source.Content, Acceptance: acceptance, ThreadID: source.ThreadID, AssigneeMemberID: worker.ID}
	task, err := admitTask(tx, events, p, in, notice, admissionAuthority{source: source.ID, kind: domain.PolicyAuthority, generation: 1, grants: grants})
	if err != nil {
		return nil, err
	}
	if pending != nil {
		return &task, tx.RouteInvestigation(*pending, notice.ID, worker.ID, now())
	}
	return &task, nil
}
