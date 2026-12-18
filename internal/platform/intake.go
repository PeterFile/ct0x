package platform

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

type chatAdmission struct {
	Route    routeproposal.Proposal `json:"route"`
	Decision *domain.Decision       `json:"decision,omitempty"`
	Task     *domain.Task           `json:"task,omitempty"`
}

func admissionRecord(source domain.Message) domain.IdempotencyRecord {
	return domain.IdempotencyRecord{Operation: "admit_channel_message", ActorID: domain.LocalUser,
		ScopeID: source.ChannelID, Key: string(source.ID), PayloadSHA256: hash(source.Content), CreatedAt: now()}
}

func taskRouteSource(r domain.Reader, source domain.Message) (routeproposal.Proposal, bool, error) {
	record, err := r.Idempotency(admissionRecord(source))
	if err != nil {
		return routeproposal.Proposal{}, false, err
	}
	if record == nil || len(record.Result) == 0 {
		return messageRouteProposal(r, source)
	}
	var admitted chatAdmission
	err = json.Unmarshal(record.Result, &admitted)
	return admitted.Route, err == nil, err
}

func admitChatProposal(tx domain.Transaction, events *[]domain.Event, source domain.Message, recipients []domain.ID, route routeproposal.Proposal, handoff *domain.Message) (*domain.Decision, *domain.Task, error) {
	if !localRouteTextInScope(source.Scope, source) || route.Intent == routeproposal.DiscussOnly || route.Intent == routeproposal.HoldWork {
		return nil, nil, domain.Forbidden
	}
	blocked, err := chatWorkBlocked(tx, source)
	if err != nil {
		return nil, nil, err
	}
	if blocked {
		return nil, nil, domain.Forbidden
	}
	record := admissionRecord(source)
	prior, err := tx.ReserveIdempotency(record)
	if err != nil {
		return nil, nil, err
	}
	if prior != nil {
		var admitted chatAdmission
		err := json.Unmarshal(prior.Result, &admitted)
		return admitted.Decision, admitted.Task, err
	}
	result := chatAdmission{Route: route}
	result.Decision, result.Task, err = decideChatAdmission(tx, events, source, recipients, route)
	if err != nil {
		return nil, nil, err
	}
	if handoff != nil && result.Task != nil {
		handoff.References, err = messageReferences(tx, source.Scope, handoff.References)
		if err != nil {
			return nil, nil, err
		}
		handoff.ID, handoff.Scope, handoff.TaskID, handoff.SubareaID, handoff.CreatedAt = newID(), source.Scope, result.Task.ID, result.Task.ID, now()
		if _, err = insertMessage(tx, events, *handoff); err != nil {
			return nil, nil, err
		}
		if err = linkTaskMessage(tx, source.Scope, result.Task.ID, handoff.ID, handoff.SenderID, "handoff"); err != nil {
			return nil, nil, err
		}
	}
	record.Result, err = json.Marshal(result)
	if err != nil {
		return nil, nil, err
	}
	if err := tx.CompleteIdempotency(record); err != nil {
		return nil, nil, err
	}
	return result.Decision, result.Task, nil
}

func decideChatAdmission(tx domain.Transaction, events *[]domain.Event, source domain.Message, recipients []domain.ID, route routeproposal.Proposal) (*domain.Decision, *domain.Task, error) {
	p, err := policy(tx, source.Scope)
	if err != nil {
		return nil, nil, err
	}
	candidate, err := extractTask(tx, source, route)
	if err != nil {
		return nil, nil, err
	}
	if !candidate.known {
		d := domain.Decision{ID: newID(), Scope: source.Scope, Kind: domain.ClarificationDecision, Relay: "origin_channel",
			Status: domain.DecisionOpen, SourceMessageID: source.ID, AuthorMemberID: domain.LocalUser, Version: 1, CreatedAt: now(),
			Question: domain.DecisionQuestion{Text: "请说明这次工作要交付什么？", Facts: source.Content,
				Action: domain.ContinueWork, PolicyRevision: p.Revision}}
		emit(events, domain.EventDecision, source.Scope, d.ID)
		return &d, nil, tx.SaveDecision(d)
	}
	if err := recordTaskTextSources(tx, source, candidate.sources); err != nil {
		return nil, nil, err
	}
	in := candidate.input
	requested := source.RecipientMemberIDs
	if len(requested) == 0 {
		requested = recipients
	}
	workers, err := availableWorkers(tx, source.Scope, p, requested)
	if err != nil {
		return nil, nil, err
	}
	if len(workers) == 1 {
		in.AssigneeMemberID = workers[0].ID
		t, err := admitTask(tx, events, p, in, source, admissionAuthority{source: source.ID, kind: domain.ExplicitAuthority, generation: 1})
		if err != nil {
			return nil, nil, err
		}
		return nil, &t, nil
	}
	question := "由谁负责这个子区？"
	if len(workers) == 0 {
		question = "没有可用的负责人，请检查成员和 Agent。"
	}
	options := make([]domain.DecisionOption, 0, len(workers)+1)
	for _, worker := range workers {
		options = append(options, domain.DecisionOption{Label: worker.Name, Effect: "assign", MemberID: worker.ID})
	}
	options = append(options, domain.DecisionOption{Label: "继续讨论", Effect: "dismiss"})
	d := domain.Decision{ID: newID(), Scope: source.Scope, Kind: domain.ClarificationDecision, Relay: "origin_channel",
		Status: domain.DecisionOpen, SourceMessageID: source.ID, AuthorMemberID: domain.LocalUser, Version: 1, CreatedAt: now(),
		Question: domain.DecisionQuestion{Text: question, Facts: in.Description, Action: domain.ChooseOwner, PolicyRevision: p.Revision, RequestedTask: &in, Options: options}}
	emit(events, domain.EventDecision, source.Scope, d.ID)
	return &d, nil, tx.SaveDecision(d)
}

type chatTaskCandidate struct {
	input   domain.TaskInput
	sources domain.TaskTextSources
	known   bool
}

func extractTask(r domain.Reader, source domain.Message, proposed routeproposal.Proposal) (chatTaskCandidate, error) {
	candidate := chatTaskCandidate{input: domain.TaskInput{
		Title: taskRouteTitle(source.Content), Description: source.Content,
	}}
	route := proposed
	var objective domain.Message
	var err error
	if route.Intent == routeproposal.ContinueTask || route.ObjectiveMessageID != "" {
		objective, err = routedObjective(r, source, route.ObjectiveMessageID)
	}
	if err != nil {
		return candidate, err
	}
	candidate.known = (route.Intent == routeproposal.NewWork && strings.TrimSpace(route.GoalSummary) != "") ||
		(route.Intent == routeproposal.ContinueTask && objective.ID != "")
	if !candidate.known {
		return candidate, nil
	}
	candidate.sources.GoalSummary = route.GoalSummary
	fallback := source.Content
	if objective.ID != "" {
		_, revision, err := currentTaskTextSource(r, source, objective.ID)
		if err != nil {
			return candidate, err
		}
		fallback = objective.Content
		candidate.input.Description += "\n" + objective.Content
		candidate.sources.ObjectiveMessageID, candidate.sources.ObjectiveRevision = objective.ID, revision
	}
	candidate.input.Title = compactTaskTitle(route.GoalSummary, fallback)
	candidate.input.Description += "\n目标摘要：" + route.GoalSummary
	if requirement := route.Requirement; requirement != nil {
		original, revision, err := currentRouteRequirement(r, source, *requirement)
		if err != nil {
			return candidate, err
		}
		candidate.input.Requirement = requirement.Quote
		candidate.sources.RequirementQuote = requirement.Quote
		candidate.sources.RequirementMessageID, candidate.sources.RequirementRevision = original.ID, revision
	}
	_, constraints, err := effectiveWork(r, source.Scope, domain.Task{}, false)
	if err != nil {
		return candidate, err
	}
	if len(constraints) != 0 {
		candidate.input.Description += "\n" + strings.Join(constraints, "\n")
	}
	return candidate, nil
}

func recordTaskTextSources(tx domain.Transaction, source domain.Message, sources domain.TaskTextSources) error {
	if sources == (domain.TaskTextSources{}) {
		return nil
	}
	payload, err := json.Marshal(sources)
	if err != nil {
		return err
	}
	return tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: source.Scope, ActorID: domain.Platform, Type: domain.TaskTextSourcesEvent,
		EntityType: "message", EntityID: source.ID, Payload: payload, CreatedAt: now()})
}

func effectiveWork(r domain.Reader, scope domain.Scope, task domain.Task, includeGoal bool) (domain.Message, []string, error) {
	var goal domain.Message
	var constraints []string
	facts, err := r.ContextFacts(scope, task.ID)
	if err != nil {
		return goal, nil, err
	}
	for _, fact := range facts {
		if fact.TaskRevision != task.Revision || (fact.Kind != domain.FactConstraint && (!includeGoal || fact.Kind != domain.FactGoal)) {
			continue
		}
		source, err := r.Message(scope, fact.SourceMessageID)
		if errors.Is(err, domain.NotFound) {
			continue
		}
		if err != nil {
			return goal, nil, err
		}
		if source.SourceKind != domain.SourceUser || source.SenderID != domain.LocalUser {
			continue
		}
		if fact.Kind == domain.FactConstraint {
			constraints = append(constraints, fact.Content)
		} else if strings.TrimSpace(fact.Content) != "" && goal.ID == "" {
			goal = source
		}
	}
	return goal, constraints, nil
}

func eligibleWorker(r domain.Reader, scope domain.Scope, p domain.Policy, task domain.ID) (func(domain.Member) bool, error) {
	project, err := r.Project(scope.ProjectID)
	if err != nil {
		return nil, err
	}
	nodes, ok := r.(interface {
		workerAvailable(domain.ExecutionNodeID, domain.Member) bool
	})
	if !ok {
		return nil, domain.PreconditionFailed
	}
	return func(m domain.Member) bool {
		return m.Status == domain.MemberActive && (m.TaskID == "" || m.TaskID == task) && policyWorkerAllowed(p, m.ID) &&
			nodes.workerAvailable(project.NodeID, m)
	}, nil
}

func availableWorkers(tx domain.Reader, scope domain.Scope, p domain.Policy, recipients []domain.ID) ([]domain.Member, error) {
	eligible, err := eligibleWorker(tx, scope, p, "")
	if err != nil {
		return nil, err
	}
	var workers []domain.Member
	for q := (domain.PageQuery{Limit: 100}); ; {
		page, err := tx.Members(scope, q)
		if err != nil {
			return nil, err
		}
		for _, member := range page.Items {
			if (len(recipients) > 0 && !slices.Contains(recipients, member.ID)) || !eligible(member) {
				continue
			}
			workers = append(workers, member)
		}
		if page.NextCursor == "" {
			return workers, nil
		}
		q.Before = page.NextCursor
	}
}

func firstWorkDirective(text string) string {
	directive, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	if end := strings.IndexAny(directive, "。；;！？?!"); end >= 0 {
		return directive[:end]
	}
	return directive
}
