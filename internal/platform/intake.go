package platform

import (
	"errors"
	"slices"
	"strings"

	"agentworkspace/internal/coordination"
	"agentworkspace/internal/domain"
)

func admitChat(tx domain.Transaction, events *[]domain.Event, source domain.Message, recipients []domain.ID, explicit bool) (*domain.Decision, *domain.Task, error) {
	if source.SourceKind != domain.SourceUser || source.SenderID != domain.LocalUser {
		return nil, nil, domain.Forbidden
	}
	p, err := policy(tx, source.Scope)
	if err != nil {
		return nil, nil, err
	}
	in, known, err := extractTask(tx, source, explicit)
	if err != nil {
		return nil, nil, err
	}
	if !known {
		d := domain.Decision{ID: newID(), Scope: source.Scope, Kind: domain.ClarificationDecision, Relay: "origin_thread",
			Status: domain.DecisionOpen, SourceMessageID: source.ID, AuthorMemberID: domain.LocalUser, Version: 1, CreatedAt: now(),
			Question: domain.DecisionQuestion{Text: "请说明这次工作要交付什么？", Facts: source.Content,
				Action: domain.ContinueWork, PolicyRevision: p.Revision}}
		emit(events, domain.EventDecision, source.Scope, d.ID)
		return &d, nil, tx.SaveDecision(d)
	}
	op := taskOperation(in)
	preview, workers, err := assessPolicy(tx, source.Scope, p, op, recipients, explicit)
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
	question, options, err := authorizationOptions(tx, source.Scope, op, workers)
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

func authorizationOptions(r domain.Reader, scope domain.Scope, op domain.PolicyOperation, workers []domain.Member) (string, []domain.DecisionOption, error) {
	question := "是否授权执行此请求？"
	options := []domain.DecisionOption{}
	if op == domain.TextWork {
		if len(workers) <= 1 {
			options = append(options, domain.DecisionOption{Label: "授权本次", Effect: "authorize"},
				domain.DecisionOption{Label: "持续允许文字工作", Effect: "authorize_permanent"})
		} else {
			question = "请确认这次工作的负责人"
			for _, worker := range workers[:min(len(workers), 6)] {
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
		for _, worker := range workers[:min(len(workers), 6)] {
			grants, err := workspaceGrants(r, scope, worker.ID, write)
			if err != nil {
				return "", nil, err
			}
			for _, g := range grants {
				target := " · " + worker.Name + " · " + g.Root
				options = append(options,
					domain.DecisionOption{Label: "授权本次" + action + target, Effect: "authorize", MemberID: worker.ID, GrantID: g.ID},
					domain.DecisionOption{Label: "持续允许此话题的" + action + target, Effect: "authorize_permanent", MemberID: worker.ID, GrantID: g.ID})
			}
		}
	}
	return question, append(options, domain.DecisionOption{Label: "继续讨论", Effect: "dismiss"}), nil
}

func taskOperation(in domain.TaskInput) domain.PolicyOperation {
	if in.WorkspaceWrite {
		return domain.WorkspaceWrite
	}
	title := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(in.Title, "目标：")))
	for _, prefix := range []string{"调查", "请调查", "请帮我调查", "帮我调查", "只读调查", "请只读调查", "please investigate "} {
		if strings.HasPrefix(title, prefix) {
			return domain.ReadOnlyInvestigation
		}
	}
	return domain.TextWork
}

func extractTask(tx domain.Reader, source domain.Message, explicit bool) (domain.TaskInput, bool, error) {
	in := domain.TaskInput{Title: coordination.Title(source.Content), Description: source.Content, Acceptance: "按讨论中的要求交付，供用户验收",
		ThreadID: source.ThreadID}
	known := !explicit
	writeText := source.Content
	var writeLimits []string
	if explicit {
		page, err := tx.History(source.Scope, domain.HistoryQuery{PageQuery: domain.PageQuery{Limit: 12}})
		if err != nil {
			return in, false, err
		}
		var objective domain.Message
		var candidates []domain.Message
		for _, m := range page.Items {
			if m.Sequence >= source.Sequence {
				continue
			}
			text := strings.TrimSpace(m.Content)
			goal, hasGoal := strings.CutPrefix(text, "目标：")
			request := m.SourceKind == domain.SourceUser && coordination.Classify(text) == coordination.RequestWork
			plan, hasPlan := strings.CutPrefix(text, "计划：")
			isObjective := m.SourceKind == domain.SourceUser && hasGoal && strings.TrimSpace(goal) != "" || request ||
				m.ID == source.ReplyToMessageID && hasPlan && strings.TrimSpace(plan) != ""
			acceptance, hasAcceptance := strings.CutPrefix(text, "验收：")
			if isObjective && objective.ID == "" {
				objective = m
			}
			if isObjective || m.SourceKind == domain.SourceUser && hasAcceptance && strings.TrimSpace(acceptance) != "" {
				candidates = append(candidates, m)
			}
		}
		facts, err := tx.ThreadState(source.Scope, "")
		if err != nil {
			return in, false, err
		}
		var constraints []string
		for _, fact := range facts {
			if fact.Kind != domain.ThreadConstraint && (fact.Kind != domain.ThreadGoal || objective.ID != "") {
				continue
			}
			m, err := tx.Message(source.Scope, fact.SourceMessageID)
			if errors.Is(err, domain.NotFound) {
				continue
			}
			if err != nil {
				return in, false, err
			}
			if m.SourceKind != domain.SourceUser || m.SenderID != domain.LocalUser || m.Sequence >= source.Sequence {
				continue
			}
			if fact.Kind == domain.ThreadConstraint {
				constraints = append(constraints, fact.Content)
			} else if goal, ok := strings.CutPrefix(strings.TrimSpace(fact.Content), "目标："); ok && strings.TrimSpace(goal) != "" {
				objective = m
				candidates = append(candidates, m)
			}
		}
		if objective.ID != "" {
			in.Title = coordination.Title(objective.Content)
			writeText += "\n" + objective.Content
			slices.Reverse(candidates)
			for _, m := range candidates {
				in.Description += "\n" + m.Content
				if _, acceptance, ok := strings.Cut(m.Content, "验收："); ok && strings.TrimSpace(acceptance) != "" && m.SourceKind == domain.SourceUser {
					in.Acceptance = acceptance
					writeLimits = append(writeLimits, "验收："+acceptance)
				}
			}
			for _, constraint := range constraints {
				in.Description += "\n" + constraint
			}
			writeLimits = append(writeLimits, constraints...)
			known = true
		}
	}
	if coordination.WorkspaceWriteRequested(writeText, writeLimits...) {
		in.Kind, in.WorkspaceWrite = domain.CodingTask, true
	}
	return in, known, nil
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

func activeTopicTasks(r domain.Reader, scope domain.Scope) ([]domain.Task, error) {
	tasks, err := r.ThreadTasks(scope)
	return slices.DeleteFunc(tasks, func(t domain.Task) bool {
		return t.Status != domain.TaskOpen && t.Status != domain.TaskSubmitted && t.Status != domain.TaskHandoverPending
	}), err
}

func admissionLimit(p domain.Policy) int {
	if p.MaxAdmissions > 0 {
		return p.MaxAdmissions
	}
	return 4
}
