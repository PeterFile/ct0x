package platform

import (
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"agentworkspace/internal/coordination"
	"agentworkspace/internal/domain"
)

func topicForMessage(tx domain.Transaction, scope domain.Scope, in domain.MessageInput, previous domain.Message) (domain.Scope, error) {
	if scope.ThreadID != "" || in.ThreadID != "" {
		return threadScope(tx, scope, in.ThreadID)
	}
	title := coordination.ExplicitTopic(strings.TrimSpace(in.Content))
	issue := coordination.Issue(in.Content)
	if title != "" || issue != "" {
		key := title
		if issue != "" {
			key = issue
		}
		t, err := tx.ThreadByKey(scope, key)
		if errors.Is(err, domain.NotFound) {
			if title == "" {
				title = issue
			}
			t = domain.Thread{ID: newID(), Scope: scope, TopicKey: key, Title: title, IssueID: issue, Status: domain.ThreadOpen, CreatedAt: now()}
			err = tx.SaveThread(t)
		}
		scope.ThreadID = t.ID
		return scope, err
	}
	if previous.ID != "" {
		return threadScope(tx, scope, previous.EffectiveThreadID)
	}
	content := strings.ToLower(in.Content)
	var found domain.ID
	for q := (domain.PageQuery{Limit: 100}); ; {
		page, err := tx.Threads(scope, q)
		if err != nil {
			return scope, err
		}
		for _, t := range page.Items {
			title := strings.ToLower(t.Title)
			if t.IssueID != "" {
				title = strings.Join(strings.Fields(strings.ReplaceAll(title, strings.ToLower(t.IssueID), "")), " ")
			}
			if t.Status != domain.ThreadOpen || t.TopicKey == "channel" || utf8.RuneCountInString(title) < 3 || !strings.Contains(content, title) {
				continue
			}
			if found != "" {
				return threadScope(tx, scope, "")
			}
			found = t.ID
		}
		if page.NextCursor == "" {
			break
		}
		q.Before = page.NextCursor
	}
	return threadScope(tx, scope, found)
}

func admitChat(tx domain.Transaction, events *[]domain.Event, source domain.Message, recipients []domain.ID, explicit bool) (*domain.Decision, *domain.Task, error) {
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
	workers, err := availableWorkers(tx, source.Scope, p, recipients)
	if err != nil {
		return nil, nil, err
	}
	if len(workers) == 1 {
		in.AssigneeMemberID = workers[0].ID
	}
	active, err := tx.ThreadTasks(source.Scope)
	if err != nil {
		return nil, nil, err
	}
	admissions := 0
	for _, t := range active {
		if t.Status == domain.TaskOpen || t.Status == domain.TaskSubmitted || t.Status == domain.TaskHandoverPending {
			admissions++
		}
	}
	enabled := p.Enabled && p.AllowPreparation && p.AllowAutoText
	var pinnedGrants []domain.ID
	if in.WorkspaceWrite && p.TopicWrite != nil && len(workers) == 1 && workers[0].ID == p.TopicWrite.MemberID {
		grant, err := tx.Grant(source.Scope, p.TopicWrite.GrantID)
		if err != nil && !errors.Is(err, domain.NotFound) {
			return nil, nil, err
		}
		if validWriteGrant(grant, workers[0].ID) {
			pinnedGrants = []domain.ID{grant.ID}
		}
	}
	usesProjectDefault := p.ID == "" || (p.TopicWrite != nil && p.TopicWrite.InheritsChannel && p.TopicWrite.ChannelPolicyID == "")
	textAllowed := !in.WorkspaceWrite && (enabled || (explicit && usesProjectDefault))
	if len(workers) == 1 && admissions < admissionLimit(p) && (textAllowed || len(pinnedGrants) != 0) {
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

		t, err := createTask(tx, events, source.Scope, in)
		if err != nil {
			return nil, nil, err
		}
		authority := domain.ExplicitAuthority
		if !explicit || len(pinnedGrants) != 0 {
			authority = domain.PolicyAuthority
		}
		_, a, err := assign(tx, source.Scope, t, in.AssigneeMemberID, p, source.ID, authority, 1, pinnedGrants)
		if err != nil {
			return nil, nil, err
		}
		if err := seedTask(tx, events, source.Scope, t, a, source); err != nil {
			return nil, nil, err
		}
		return nil, &t, nil
	}
	question := "是否授权执行此请求？"
	facts := in.Description
	options := []domain.DecisionOption{{Label: "授权本次", Effect: "authorize"}}
	if !in.WorkspaceWrite {
		options = append(options, domain.DecisionOption{Label: "持续允许文字工作", Effect: "authorize_permanent"})
	} else if len(workers) == 1 {
		grants, err := writeGrants(tx, source.Scope, workers[0].ID)
		if err != nil {
			return nil, nil, err
		}
		for _, g := range grants {
			label := "持续允许此话题的获准写入"
			if len(grants) > 1 {
				label += " · " + g.Root
			} else {
				facts += "\n持续授权目录 " + g.Root
			}
			options = append(options, domain.DecisionOption{Label: label, Effect: "authorize_permanent", MemberID: workers[0].ID, GrantID: g.ID})
		}
		if len(grants) > 0 {
			facts += "\n持续授权成员 " + workers[0].Name
		}
	}
	options = append(options, domain.DecisionOption{Label: "继续讨论", Effect: "dismiss"})
	if len(workers) > 1 {
		question = "请确认这次工作的负责人"
		options = options[:0]
		for _, member := range workers[:min(len(workers), 6)] {
			options = append(options, domain.DecisionOption{Label: "由 " + member.Name + " 执行", Effect: "authorize", MemberID: member.ID})
		}
		options = append(options, domain.DecisionOption{Label: "继续讨论", Effect: "dismiss"})
	}
	d := domain.Decision{ID: newID(), Scope: source.Scope, Kind: domain.AuthorizationDecision, Relay: "origin_thread",
		Status: domain.DecisionOpen, SourceMessageID: source.ID, AuthorMemberID: domain.LocalUser, Version: 1, CreatedAt: now(),
		Question: domain.DecisionQuestion{Text: question, Facts: facts, Action: domain.AuthorizeWork, PolicyRevision: p.Revision,
			RequestedTask: &in, Options: options}}
	emit(events, domain.EventDecision, source.Scope, d.ID)
	return &d, nil, tx.SaveDecision(d)
}

func extractTask(tx domain.Reader, source domain.Message, explicit bool) (domain.TaskInput, bool, error) {
	in := domain.TaskInput{Title: coordination.Title(source.Content), Description: source.Content, Acceptance: "按讨论中的要求交付，供用户验收",
		ThreadID: source.ThreadID}
	known := !explicit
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
		if objective.ID == "" {
			facts, err := tx.ThreadState(source.Scope, "")
			if err != nil {
				return in, false, err
			}
			for _, fact := range facts {
				goal, ok := strings.CutPrefix(strings.TrimSpace(fact.Content), "目标：")
				if fact.Kind != domain.ThreadGoal || !ok || strings.TrimSpace(goal) == "" {
					continue
				}
				m, err := tx.Message(source.Scope, fact.SourceMessageID)
				if errors.Is(err, domain.NotFound) {
					continue
				}
				if err != nil {
					return in, false, err
				}
				if m.SourceKind == domain.SourceUser && m.Sequence < source.Sequence {
					objective = m
					candidates = append(candidates, m)
					break
				}
			}
		}
		if objective.ID != "" {
			in.Title = coordination.Title(objective.Content)
			slices.Reverse(candidates)
			for _, m := range candidates {
				in.Description += "\n" + m.Content
				if _, acceptance, ok := strings.Cut(m.Content, "验收："); ok && strings.TrimSpace(acceptance) != "" && m.SourceKind == domain.SourceUser {
					in.Acceptance = acceptance
				}
			}
			known = true
		}
	}
	for _, marker := range []string{"修改文件", "写入文件", "替换文件", "更新工作区", "改代码", "修改代码", "改仓库", "实现代码", "git worktree"} {
		if strings.Contains(strings.ToLower(in.Description), marker) {
			in.Kind, in.WorkspaceWrite = domain.CodingTask, true
			break
		}
	}
	return in, known, nil
}

func availableWorkers(tx domain.Reader, scope domain.Scope, p domain.Policy, recipients []domain.ID) ([]domain.Member, error) {
	var workers []domain.Member
	for q := (domain.PageQuery{Limit: 100}); ; {
		page, err := tx.Members(scope, q)
		if err != nil {
			return nil, err
		}
		for _, member := range page.Items {
			if member.TaskID != "" || (len(recipients) > 0 && !slices.Contains(recipients, member.ID)) ||
				(len(p.AllowedWorkerIDs) > 0 && !slices.Contains(p.AllowedWorkerIDs, member.ID) && member.ID != p.CoordinatorMemberID) {
				continue
			}
			if len(recipients) == 0 && member.ID == p.CoordinatorMemberID {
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
