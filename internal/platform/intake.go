package platform

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

const chatAcceptanceDefault = "按讨论中的要求交付，供用户验收"

func admitChat(tx domain.Transaction, events *[]domain.Event, source domain.Message, recipients []domain.ID) (*domain.Decision, *domain.Task, error) {
	if source.SourceKind != domain.SourceUser || source.SenderID != domain.LocalUser {
		return nil, nil, domain.Forbidden
	}
	p, err := policy(tx, source.Scope)
	if err != nil {
		return nil, nil, err
	}
	route, found, err := messageRouteProposal(tx, source)
	if err != nil {
		return nil, nil, err
	}
	if !found {
		return nil, nil, domain.PreconditionFailed
	}
	if route.Intent == routeproposal.BeginWork {
		continued, err := continueAuthorizedChatTask(tx, events, source, recipients, route)
		if err != nil || continued != nil {
			return nil, continued, err
		}
	}
	candidate, err := extractTask(tx, source)
	if err != nil {
		return nil, nil, err
	}
	if !candidate.known {
		d := domain.Decision{ID: newID(), Scope: source.Scope, Kind: domain.ClarificationDecision, Relay: "origin_thread",
			Status: domain.DecisionOpen, SourceMessageID: source.ID, AuthorMemberID: domain.LocalUser, Version: 1, CreatedAt: now(),
			Question: domain.DecisionQuestion{Text: "请说明这次工作要交付什么？", Facts: source.Content,
				Action: domain.ContinueWork, PolicyRevision: p.Revision}}
		emit(events, domain.EventDecision, source.Scope, d.ID)
		return &d, nil, tx.SaveDecision(d)
	}
	if err := recordTaskTextSources(tx, source, candidate.sources); err != nil {
		return nil, nil, err
	}
	if route.Intent == routeproposal.RequestWork && candidate.directoryBlock == "" && len(source.Content) <= 1024 {
		if err := tx.InsertThreadFact(domain.ThreadFact{Scope: source.Scope, Revision: 1, Kind: domain.ThreadGoal,
			Content: source.Content, SourceMessageID: source.ID, SourceSequence: source.Sequence, ConfirmedAt: source.CreatedAt}); err != nil {
			return nil, nil, err
		}
		emit(events, domain.EventThread, source.Scope, source.ID)
	}
	in := candidate.input
	op := candidate.operation
	preview, workers, err := assessPolicy(tx, source.Scope, p, op, recipients, candidate.directoryBlock, &candidate.target)
	if err != nil {
		return nil, nil, err
	}
	if route.Intent == routeproposal.BeginWork && preview.Eligible {
		confirmed := op == domain.TextWork && route.ObjectiveMessageID != ""
		if op != domain.TextWork && matchesTopicGrant(topicGrantRule(p, op), preview.MemberID, preview.GrantIDs) {
			objective := candidate.sources.ObjectiveMessageID
			if objective != "" && (objective == route.ObjectiveMessageID || objective == source.ReplyToMessageID) {
				confirmed, err = beginsApprovedTopicWork(tx, p, source, objective, op)
				if err != nil {
					return nil, nil, err
				}
			}
		}
		if !confirmed {
			preview.Eligible = false
			preview.Reason = "请确认这次开始的工作及执行范围"
		}
	}
	in.AssigneeMemberID = preview.MemberID
	if preview.Eligible {
		for q := (domain.PageQuery{Limit: 100}); ; {
			page, err := tx.PendingDecisions(source.Scope, q)
			if err != nil {
				return nil, nil, err
			}
			for _, d := range page.Items {
				if d.Kind != domain.AuthorizationDecision || d.Question.RequestedTask == nil || d.Question.RequestedTask.Title != in.Title {
					continue
				}
				at := now()
				d.Status, d.WithdrawnAt = domain.DecisionWithdrawn, &at
				if err := tx.SaveDecision(d); err != nil {
					return nil, nil, err
				}
				emit(events, domain.EventDecision, d.Scope, d.ID)
			}
			if page.NextCursor == "" {
				break
			}
			q.Before = page.NextCursor
		}

		t, err := admitTask(tx, events, p, in, source, admissionAuthority{source: source.ID, kind: domain.PolicyAuthority, generation: 1, grants: preview.GrantIDs})
		if err != nil {
			return nil, nil, err
		}
		return nil, &t, nil
	}
	question, options, err := authorizationOptions(tx, source.Scope, op, workers, route.Intent == routeproposal.RequestWork, candidate.directoryBlock, &candidate.target)
	if err != nil {
		return nil, nil, err
	}
	d := domain.Decision{ID: newID(), Scope: source.Scope, Kind: domain.AuthorizationDecision, Relay: "origin_thread",
		Status: domain.DecisionOpen, SourceMessageID: source.ID, AuthorMemberID: domain.LocalUser, Version: 1, CreatedAt: now(),
		Question: domain.DecisionQuestion{Text: question, Facts: in.Description + "\n" + preview.Reason, Action: domain.AuthorizeWork, PolicyRevision: p.Revision,
			PolicyOperation: op,
			RequestedTask:   &in, Options: options}}
	emit(events, domain.EventDecision, source.Scope, d.ID)
	return &d, nil, tx.SaveDecision(d)
}

func authorizationOptions(r domain.Reader, scope domain.Scope, op domain.PolicyOperation, workers []domain.Member, permanent bool, directoryBlock string, target *routedDirectory) (string, []domain.DecisionOption, error) {
	const workerLimit = 6
	question := "是否授权执行此请求？"
	options := []domain.DecisionOption{}
	dismiss := domain.DecisionOption{Label: "继续讨论", Effect: "dismiss"}
	if directoryBlock != "" {
		return directoryBlock, []domain.DecisionOption{dismiss}, nil
	}
	if op == domain.TextWork {
		if len(workers) <= 1 {
			options = append(options, domain.DecisionOption{Label: "授权本次", Effect: "authorize"})
			if permanent {
				options = append(options, domain.DecisionOption{Label: "持续允许文字工作", Effect: "authorize_permanent"})
			}
		} else {
			question = "请确认这次工作的负责人"
			for _, worker := range workers[:min(len(workers), workerLimit)] {
				options = append(options, domain.DecisionOption{Label: "由 " + worker.Name + " 执行", Effect: "authorize", MemberID: worker.ID})
			}
		}
	} else {
		question = "请确认这次工作的负责人和授权目录"
		write := op == domain.WorkspaceWrite
		action := "只读调查"
		if write {
			action = "写入"
		}
		grantsByWorker, err := directoryOptionGrants(r, scope, workers, write, target)
		if err != nil {
			return "", nil, err
		}
		shown := 0
		for _, worker := range workers {
			grants := grantsByWorker[worker.ID]
			if len(grants) == 0 {
				continue
			}
			for _, g := range grants {
				target := " · " + worker.Name + " · " + g.Root
				options = append(options, domain.DecisionOption{Label: "授权本次" + action + target, Effect: "authorize", MemberID: worker.ID, GrantID: g.ID})
				if permanent {
					options = append(options, domain.DecisionOption{Label: "持续允许此话题的" + action + target, Effect: "authorize_permanent", MemberID: worker.ID, GrantID: g.ID})
				}
			}
			shown++
			if shown == workerLimit {
				break
			}
		}
	}
	return question, append(options, dismiss), nil
}

func directoryOptionGrants(r domain.Reader, scope domain.Scope, workers []domain.Member, write bool, target *routedDirectory) (map[domain.ID][]domain.WorkspaceGrant, error) {
	if len(workers) == 0 {
		return nil, nil
	}
	grantsByWorker := make(map[domain.ID][]domain.WorkspaceGrant, len(workers))
	for _, worker := range workers {
		grantsByWorker[worker.ID] = nil
	}
	for q := (domain.PageQuery{Limit: 100}); ; {
		page, err := r.Grants(scope, q)
		if err != nil {
			return nil, err
		}
		for _, grant := range page.Items {
			if grants, eligible := grantsByWorker[grant.MemberID]; eligible && usableGrant(grant, grant.MemberID, write) && (target == nil || target.matches(grant)) {
				grantsByWorker[grant.MemberID] = append(grants, grant)
			}
		}
		if page.NextCursor == "" {
			return grantsByWorker, nil
		}
		q.Before = page.NextCursor
	}
}

type chatTaskCandidate struct {
	input          domain.TaskInput
	sources        domain.TaskTextSources
	operation      domain.PolicyOperation
	target         routedDirectory
	directoryBlock string
	known          bool
}

func extractTask(r domain.Reader, source domain.Message) (chatTaskCandidate, error) {
	candidate := chatTaskCandidate{operation: domain.TextWork, input: domain.TaskInput{
		Title: taskRouteTitle(source.Content), Description: source.Content, Acceptance: chatAcceptanceDefault, ThreadID: source.ThreadID,
	}}
	route, objective, block, err := routedWork(r, source)
	if err != nil {
		return candidate, err
	}
	candidate.known = route.Intent == routeproposal.RequestWork || (route.Intent == routeproposal.BeginWork && objective.ID != "") ||
		(route.Intent == routeproposal.Discuss && route.Workspace.Need == routeproposal.WorkspaceRead)
	if !candidate.known {
		return candidate, nil
	}
	candidate.sources.GoalSummary = route.GoalSummary
	if objective.ID != "" {
		_, revision, err := currentTaskTextSource(r, source, objective.ID)
		if err != nil {
			return candidate, err
		}
		candidate.input.Title = taskRouteTitle(objective.Content)
		candidate.input.Description += "\n" + objective.Content
		candidate.sources.ObjectiveMessageID, candidate.sources.ObjectiveRevision = objective.ID, revision
	}
	candidate.input.Description += "\n目标摘要：" + route.GoalSummary
	if route.Acceptance != nil {
		acceptance, revision, err := currentRouteCriterion(r, source, *route.Acceptance)
		if err != nil {
			return candidate, err
		}
		candidate.input.Acceptance = route.Acceptance.Quote
		candidate.sources.AcceptanceQuote = route.Acceptance.Quote
		candidate.sources.AcceptanceMessageID, candidate.sources.AcceptanceRevision = acceptance.ID, revision
	}
	_, constraints, err := effectiveWork(r, source.Scope, domain.Task{}, false)
	if err != nil {
		return candidate, err
	}
	if len(constraints) != 0 {
		candidate.input.Description += "\n" + strings.Join(constraints, "\n")
	}
	switch route.Workspace.Need {
	case routeproposal.NoWorkspaceNeed:
		return candidate, nil
	case routeproposal.WorkspaceRead:
		candidate.operation = domain.ReadOnlyInvestigation
	case routeproposal.WorkspaceWrite:
		candidate.operation = domain.WorkspaceWrite
		candidate.input.Kind, candidate.input.WorkspaceWrite = domain.CodingTask, true
	default:
		candidate.directoryBlock = "请确认本次工作的具体目录"
		return candidate, nil
	}
	write := candidate.operation == domain.WorkspaceWrite
	if block == "" {
		block = directoryLimitReason(workDirectoryLimit(route.Workspace.Limit), write, "本次请求")
	}
	if block == "" {
		block, err = threadDirectoryRestriction(r, source.Scope, write)
		if err != nil {
			return candidate, err
		}
	}
	candidate.directoryBlock = block
	if block != "" {
		return candidate, nil
	}
	candidate.target, candidate.directoryBlock, err = directoryTarget(r, source.Scope, route.Workspace)
	return candidate, err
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
	facts, err := r.ThreadState(scope, task.ID)
	if err != nil {
		return goal, nil, err
	}
	for _, fact := range facts {
		if fact.TaskRevision != task.Revision || (fact.Kind != domain.ThreadConstraint && (!includeGoal || fact.Kind != domain.ThreadGoal)) {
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
		if fact.Kind == domain.ThreadConstraint {
			constraints = append(constraints, fact.Content)
		} else if strings.TrimSpace(fact.Content) != "" && goal.ID == "" {
			goal = source
		}
	}
	return goal, constraints, nil
}

func availableWorkers(tx domain.Reader, scope domain.Scope, p domain.Policy, recipients []domain.ID) ([]domain.Member, error) {
	return selectWorkers(tx, scope, p, recipients, p.CoordinatorMemberID)
}

func selectWorkers(tx domain.Reader, scope domain.Scope, p domain.Policy, recipients []domain.ID, preferred domain.ID) ([]domain.Member, error) {
	var workers []domain.Member
	for q := (domain.PageQuery{Limit: 100}); ; {
		page, err := tx.Members(scope, q)
		if err != nil {
			return nil, err
		}
		for _, member := range page.Items {
			if member.TaskID != "" || (member.ThreadID != "" && member.ThreadID != scope.ThreadID) ||
				(len(recipients) > 0 && !slices.Contains(recipients, member.ID)) || !policyWorkerAllowed(p, member.ID) {
				continue
			}
			if len(recipients) == 0 && member.ID == preferred {
				return []domain.Member{member}, nil
			}
			workers = append(workers, member)
		}
		if page.NextCursor == "" {
			return workers, nil
		}
		q.Before = page.NextCursor
	}
}

func admissionLimit(p domain.Policy) int {
	if p.MaxAdmissions > 0 {
		return p.MaxAdmissions
	}
	return 4
}
