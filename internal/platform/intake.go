package platform

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"agentworkspace/internal/coordination"
	"agentworkspace/internal/domain"
)

const chatAcceptanceDefault = "按讨论中的要求交付，供用户验收"

func admitChat(tx domain.Transaction, events *[]domain.Event, source domain.Message, recipients []domain.ID, explicit bool) (*domain.Decision, *domain.Task, error) {
	if source.SourceKind != domain.SourceUser || source.SenderID != domain.LocalUser {
		return nil, nil, domain.Forbidden
	}
	p, err := policy(tx, source.Scope)
	if err != nil {
		return nil, nil, err
	}
	candidate, err := extractTask(tx, source, explicit)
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
	in := candidate.input
	op, err := taskOperation(tx, source.Scope, in, p.Tier != domain.ChatOnly, candidate.investigationSources...)
	if err != nil {
		return nil, nil, err
	}
	preview, workers, err := assessPolicy(tx, source.Scope, p, op, recipients, explicit, candidate.directoryBlock)
	if err != nil {
		return nil, nil, err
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

		authority := domain.ExplicitAuthority
		if !explicit || op != domain.TextWork {
			authority = domain.PolicyAuthority
		}
		t, err := admitTask(tx, events, p, in, source, admissionAuthority{source: source.ID, kind: authority, generation: 1, grants: preview.GrantIDs})
		if err != nil {
			return nil, nil, err
		}
		return nil, &t, nil
	}
	question, options, err := authorizationOptions(tx, source.Scope, op, workers, true, candidate.directoryBlock)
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

func authorizationOptions(r domain.Reader, scope domain.Scope, op domain.PolicyOperation, workers []domain.Member, permanentDirectory bool, directoryBlock string) (string, []domain.DecisionOption, error) {
	const workerLimit = 6
	question := "是否授权执行此请求？"
	options := []domain.DecisionOption{}
	dismiss := domain.DecisionOption{Label: "继续讨论", Effect: "dismiss"}
	if directoryBlock != "" {
		return directoryBlock, []domain.DecisionOption{dismiss}, nil
	}
	if op == domain.TextWork {
		if len(workers) <= 1 {
			options = append(options, domain.DecisionOption{Label: "授权本次", Effect: "authorize"},
				domain.DecisionOption{Label: "持续允许文字工作", Effect: "authorize_permanent"})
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
		grantsByWorker, err := directoryOptionGrants(r, scope, workers, write)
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
				if permanentDirectory {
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

func directoryOptionGrants(r domain.Reader, scope domain.Scope, workers []domain.Member, write bool) (map[domain.ID][]domain.WorkspaceGrant, error) {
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
			if grants, eligible := grantsByWorker[grant.MemberID]; eligible && usableGrant(grant, grant.MemberID, write) {
				grantsByWorker[grant.MemberID] = append(grants, grant)
			}
		}
		if page.NextCursor == "" {
			return grantsByWorker, nil
		}
		q.Before = page.NextCursor
	}
}

func taskOperation(r domain.Reader, scope domain.Scope, in domain.TaskInput, inferDirectory bool, investigationSources ...string) (domain.PolicyOperation, error) {
	if in.WorkspaceWrite {
		return domain.WorkspaceWrite, nil
	}
	if len(investigationSources) == 0 {
		investigationSources = []string{in.Title, in.Description, in.Acceptance}
	}
	switch coordination.InvestigationAccess(in.Title, investigationSources...) {
	case coordination.DirectoryInvestigation:
		return domain.ReadOnlyInvestigation, nil
	case coordination.UnscopedInvestigation:
		if inferDirectory {
			project, err := r.Project(scope.ProjectID)
			if err != nil {
				return "", err
			}
			if project.RootPath != "" {
				return domain.ReadOnlyInvestigation, nil
			}
		}
	}
	return domain.TextWork, nil
}

type chatTaskCandidate struct {
	input                domain.TaskInput
	sources              domain.TaskTextSources
	investigationSources []string
	directoryBlock       string
	known                bool
}

func extractTask(tx domain.Reader, source domain.Message, explicit bool) (chatTaskCandidate, error) {
	candidate := chatTaskCandidate{known: !explicit, input: domain.TaskInput{Title: coordination.Title(source.Content), Description: source.Content,
		Acceptance: chatAcceptanceDefault, ThreadID: source.ThreadID}}
	in := &candidate.input
	workSources := []string{source.Content}
	var writeLimits []string
	var objective, acceptanceMessage domain.Message
	var candidates []domain.Message
	if explicit {
		page, err := tx.History(source.Scope, domain.HistoryQuery{PageQuery: domain.PageQuery{Limit: 12}})
		if err != nil {
			return candidate, err
		}
		for _, m := range page.Items {
			if m.Sequence >= source.Sequence {
				continue
			}
			text := strings.TrimSpace(m.Content)
			goal, hasGoal := strings.CutPrefix(text, "目标：")
			user := m.SourceKind == domain.SourceUser && m.SenderID == domain.LocalUser
			request := user && coordination.Classify(text) == coordination.RequestWork
			plan, hasPlan := strings.CutPrefix(text, "计划：")
			isObjective := user && hasGoal && strings.TrimSpace(goal) != "" || request ||
				m.ID == source.ReplyToMessageID && hasPlan && strings.TrimSpace(plan) != ""
			acceptance, hasAcceptance := strings.CutPrefix(text, "验收：")
			if isObjective && objective.ID == "" {
				objective = m
			}
			if isObjective || user && hasAcceptance && strings.TrimSpace(acceptance) != "" {
				candidates = append(candidates, m)
			}
		}
	}
	goal, constraints, err := effectiveWork(tx, source.Scope, domain.Task{}, explicit && objective.ID == "")
	if err != nil {
		return candidate, err
	}
	if goal.ID != "" && goal.Sequence < source.Sequence {
		objective = goal
		candidates = append(candidates, goal)
	}
	if objective.ID != "" {
		candidate.sources.ObjectiveMessageID = objective.ID
		in.Title = coordination.Title(objective.Content)
		workSources = append(workSources, objective.Content)
		slices.Reverse(candidates)
		for _, m := range candidates {
			in.Description += "\n" + m.Content
			if acceptance := chatAcceptance(m); acceptance != "" {
				acceptanceMessage = m
				candidate.sources.AcceptanceMessageID = m.ID
				in.Acceptance = acceptance
				writeLimits = append(writeLimits, "验收："+acceptance)
			}
		}
		candidate.known = true
	}
	if len(constraints) > 0 {
		in.Description += "\n" + strings.Join(constraints, "\n")
		writeLimits = append(writeLimits, constraints...)
	}
	if coordination.WorkspaceWriteRequested(workSources, writeLimits...) {
		in.Kind, in.WorkspaceWrite = domain.CodingTask, true
		candidate.directoryBlock = originalDirectoryRestriction(source, objective, acceptanceMessage)
		if candidate.directoryBlock == "" {
			candidate.directoryBlock = directoryConstraintReason(constraints, false, "当前话题约束")
		}
	}
	candidate.investigationSources = append(append(workSources, in.Acceptance), constraints...)
	return candidate, nil
}

func chatAcceptance(m domain.Message) string {
	if _, text, ok := strings.Cut(m.Content, "验收："); ok && strings.TrimSpace(text) != "" && m.SourceKind == domain.SourceUser && m.SenderID == domain.LocalUser {
		return text
	}
	return ""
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
		} else if text, ok := strings.CutPrefix(strings.TrimSpace(fact.Content), "目标："); ok && strings.TrimSpace(text) != "" {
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
