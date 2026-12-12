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
	active, err := tx.ActiveTasks(scope)
	if err != nil {
		return domain.Task{}, err
	}
	if len(active) >= admissionLimit(p) {
		return domain.Task{}, domain.Problem{Code: domain.Conflict, Message: "当前频道已达到任务准入上限"}
	}
	parentGrants, err := taskGrants(tx, scope, parent, a.member.ID)
	if err != nil {
		return domain.Task{}, err
	}
	grants := []domain.ID{}
	if readPreparationAllowed(p) {
		for _, grant := range parentGrants {
			if !grant.TaskOnly {
				grants = append(grants, grant.ID)
			}
		}
	}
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
	facts, err := tx.ContextFacts(scope, parent.ID)
	if err != nil {
		return child, err
	}
	revision := int64(1)
	for _, fact := range slices.Backward(facts) {
		if fact.Kind != domain.FactConstraint || fact.TaskRevision != parent.Revision {
			continue
		}
		revision = max(revision+1, fact.Revision)
		fact.TaskID, fact.TaskRevision, fact.Revision = child.ID, child.Revision, revision
		if err := tx.InsertContextFact(fact); err != nil {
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
	if delivery.Scope != turn.Scope || delivery.RecipientMemberID != turn.MemberID {
		return domain.Message{}, domain.NotFound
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

type investigationReady struct {
	policy     domain.Policy
	worker     domain.Member
	grantIDs   []domain.ID
	reportText string
	request    routeproposal.InvestigationRequest
	snapshot   string
}

func inspectInvestigation(r domain.Reader, turn domain.Turn, source domain.Message) (*investigationReady, error) {
	if source.SourceKind != domain.SourceMember || source.SenderID != turn.MemberID || source.Scope != turn.Scope ||
		turn.TaskID != "" || source.TaskID != "" ||
		turn.CancelRequestedAt != nil || (turn.State != domain.RunStarting && turn.State != domain.RunRunning && turn.State != domain.RunSucceeded) {
		return nil, nil
	}
	p, err := policy(r, source.Scope)
	if err != nil {
		return nil, err
	}
	rule := p.Investigation
	if rule == nil || !readPreparationAllowed(p) || !policyWorkerAllowed(p, rule.MemberID) {
		return nil, nil
	}
	reporter, err := r.Member(turn.Scope, turn.MemberID)
	if errors.Is(err, domain.NotFound) {
		return nil, nil
	}
	if err != nil || reporter.Status != domain.MemberActive || reporter.TaskID != "" {
		return nil, err
	}
	trigger, err := investigationTrigger(r, turn)
	if errors.Is(err, domain.NotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !localRouteTextInScope(turn.Scope, trigger) || trigger.TaskID != "" ||
		isProgressOnly(trigger.Content) || explicitDirectoryLimit(trigger.Content) == domain.WorkNoDirectory {
		return nil, nil
	}
	blocked, err := chatWorkBlocked(r, trigger)
	if err != nil || blocked {
		return nil, err
	}
	route, hasRoute, err := messageRouteProposal(r, trigger)
	if err != nil {
		return nil, err
	}
	if !hasRoute || route.Intent == routeproposal.DiscussOnly || route.Intent == routeproposal.HoldWork ||
		route.Intent == routeproposal.Clarify || route.Workspace.Limit == routeproposal.NoAccess {
		return nil, nil
	}
	var expectedDirectory *routedDirectory
	if len(rule.ReadGrantIDs) > 0 && route.Workspace.Need != routeproposal.NoWorkspaceNeed {
		exact, err := checkedRouteDirectory(r, source.Scope, trigger, false)
		if errors.Is(err, domain.PreconditionFailed) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		expectedDirectory = &exact
	}
	worker, err := r.Member(source.Scope, rule.MemberID)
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
	var selectedGrant domain.WorkspaceGrant
	for _, id := range rule.ReadGrantIDs {
		g, err := r.Grant(source.Scope, id)
		if err != nil && !errors.Is(err, domain.NotFound) {
			return nil, err
		}
		if g.TaskOnly || !usableGrant(g, worker.ID, false) {
			return nil, nil
		}
		if expectedDirectory == nil || expectedDirectory.matches(g) {
			grants = append(grants, g.ID)
			selectedGrant = g
		}
	}
	if len(rule.ReadGrantIDs) > 0 && len(grants) != 1 {
		return nil, nil
	}
	blocked, err = r.InvestigationSourceBlocked(source.Scope, source.ID, trigger)
	if err != nil || blocked {
		return nil, err
	}
	if len(grants) > 0 {
		reason, err := channelDirectoryRestriction(r, source.Scope, false)
		if err != nil || reason != "" {
			return nil, err
		}
	}
	messages := []domain.Message{trigger, source}
	if _, err := sanitizePreparationMessages(r, source.Scope, messages); err != nil {
		return nil, err
	}
	request, err := routeproposal.BuildInvestigation(messages[0].Content, messages[1].Content, rule.Keywords)
	if errors.Is(err, routeproposal.ErrInvalidInput) || errors.Is(err, routeproposal.ErrInputTooLarge) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	snapshot := routeIdentity(struct {
		Scope                         domain.Scope
		Report, Trigger, Turn, Member domain.ID
		Policy                        domain.Policy
		Grant                         domain.WorkspaceGrant
		Lease, Prompt                 string
	}{source.Scope, source.ID, trigger.ID, turn.ID, turn.MemberID, p, selectedGrant,
		hash(turn.ClaimToken), request.Prompt()})
	return &investigationReady{policy: p, worker: worker, grantIDs: grants, reportText: messages[1].Content, request: request, snapshot: snapshot}, nil
}

func evaluateInvestigation(tx domain.Transaction, events *[]domain.Event, turn domain.Turn, source domain.Message, pending domain.DispatchIntent,
	proof investigationEvaluation) (*domain.Task, error) {
	if turn.State != domain.RunSucceeded {
		return nil, nil
	}
	ready, err := inspectInvestigation(tx, turn, source)
	if err != nil || ready == nil {
		return nil, err
	}
	p, worker := ready.policy, ready.worker
	if proof.Snapshot != ready.snapshot || proof.Proposal == nil || !ready.request.Binds(*proof.Proposal) ||
		pending.Investigation.PolicyID != p.ID || pending.Investigation.Condition != proof.Proposal.Condition {
		return nil, nil
	}
	index := proof.Proposal.Condition
	rule := p.Investigation
	title := "只读调查：" + strings.TrimSpace(rule.Keywords[index])
	active, err := tx.ActiveTasks(source.Scope)
	if err != nil || slices.ContainsFunc(active, func(t domain.Task) bool { return t.Title == title }) {
		return nil, err
	}
	earlier, duplicate, err := tx.EarlierInvestigations(pending)
	if err != nil || duplicate {
		return nil, err
	}
	if len(active) >= admissionLimit(p) || earlier {
		return nil, domain.Unavailable
	}
	const acceptance = "提交调查发现、证据来源和仍需核实的问题"
	quote := []rune(ready.reportText)
	notice, err := tx.InsertMessage(domain.Message{ID: newID(), Scope: source.Scope, SenderID: domain.Platform, SourceKind: domain.SourcePlatform,
		Content: title + "\n" + acceptance, ReplyToMessageID: source.ID, QuoteExcerpt: string(quote[:min(len(quote), 240)]),
		QuotedSourceKind: source.SourceKind, CreatedAt: now()})
	if err != nil {
		return nil, err
	}
	emit(events, domain.EventMessage, notice.Scope, notice.ID)
	in := domain.TaskInput{Title: title, Description: ready.reportText, Acceptance: acceptance, AssigneeMemberID: worker.ID}
	task, err := admitTask(tx, events, p, in, notice, admissionAuthority{source: source.ID, kind: domain.PolicyAuthority, generation: 1, grants: ready.grantIDs})
	if err != nil {
		return nil, err
	}
	if err := linkTaskMessage(tx, source.Scope, task.ID, source.ID, domain.Platform, "investigation_report"); err != nil {
		return nil, err
	}
	return &task, tx.RouteInvestigation(pending, notice.ID, worker.ID, now())
}
