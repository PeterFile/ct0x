package platform

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

const chatAcceptanceDefault = "按讨论中的要求交付，供用户验收"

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

func admitChat(tx domain.Transaction, events *[]domain.Event, source domain.Message, recipients []domain.ID) (*domain.Decision, *domain.Task, error) {
	route, found, err := messageRouteProposal(tx, source)
	if err != nil {
		return nil, nil, err
	}
	if !found {
		return nil, nil, domain.PreconditionFailed
	}
	return admitChatProposal(tx, events, source, recipients, route)
}

func admitChatProposal(tx domain.Transaction, events *[]domain.Event, source domain.Message, recipients []domain.ID, route routeproposal.Proposal) (*domain.Decision, *domain.Task, error) {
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
	op := candidate.operation
	choice := workerChoice{requested: source.RecipientMemberIDs, suggested: recipients}
	preview, workers, err := assessPolicy(tx, source.Scope, p, op, choice, candidate.directoryBlock, &candidate.target)
	if err != nil {
		return nil, nil, err
	}
	kind := domain.PolicyAuthority
	explicit, grants, err := explicitChatAuthority(tx, source, p, candidate, workers)
	if err != nil {
		return nil, nil, err
	}
	if explicit {
		kind, preview.Eligible, preview.GrantIDs = domain.ExplicitAuthority, true, grants
		preview.MemberID = workers[0].ID
	}
	in.AssigneeMemberID = preview.MemberID
	if preview.Eligible {
		t, err := admitTask(tx, events, p, in, source, admissionAuthority{source: source.ID, kind: kind, generation: 1, grants: preview.GrantIDs})
		if err != nil {
			return nil, nil, err
		}
		return nil, &t, nil
	}
	block := candidate.directoryBlock
	if block == "" && len(choice.requested) != 0 && len(workers) == 0 {
		block = "指定成员暂不能交付，请检查其工具和运行器，或明确选择其他负责人"
	}
	question, options, err := authorizationOptions(tx, source.Scope, op, workers, false, block, &candidate.target)
	if err != nil {
		return nil, nil, err
	}
	if len(options) == 1 && options[0].Effect == "dismiss" && candidate.target.projectRoot && candidate.target.grantID == "" {
		choices, err := projectAccessOptions(tx, source.Scope, p, candidate.target, workers, in.WorkspaceWrite)
		if err != nil {
			return nil, nil, err
		}
		if len(choices) != 0 {
			question = "是否允许负责人仅为这项任务访问当前项目？"
			options = append(choices, options...)
			preview.Reason = "仅在这项任务中生效，其他任务仍需单独确认。"
		} else {
			question = "当前工作区限制不允许执行此操作，可以继续讨论。"
		}
	}
	d := domain.Decision{ID: newID(), Scope: source.Scope, Kind: domain.AuthorizationDecision, Relay: "origin_channel",
		Status: domain.DecisionOpen, SourceMessageID: source.ID, AuthorMemberID: domain.LocalUser, Version: 1, CreatedAt: now(),
		Question: domain.DecisionQuestion{Text: question, Facts: in.Description + "\n" + preview.Reason, Action: domain.AuthorizeWork, PolicyRevision: p.Revision,
			PolicyOperation: op, RequestedTask: &in, Options: options}}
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
		question = "是否允许负责人执行本次工作区操作？"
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
			if grants, eligible := grantsByWorker[grant.MemberID]; eligible && !grant.TaskOnly && usableGrant(grant, grant.MemberID, write) && (target == nil || target.matches(grant)) {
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

func extractTask(r domain.Reader, source domain.Message, proposed routeproposal.Proposal) (chatTaskCandidate, error) {
	candidate := chatTaskCandidate{operation: domain.TextWork, input: domain.TaskInput{
		Title: taskRouteTitle(source.Content), Description: source.Content, Acceptance: chatAcceptanceDefault,
	}}
	route, objective, block, err := resolveRoutedWork(r, source, proposed)
	if err != nil {
		return candidate, err
	}
	candidate.known = (route.Intent == routeproposal.NewWork && strings.TrimSpace(route.GoalSummary) != "") ||
		(route.Intent == routeproposal.ContinueTask && objective.ID != "")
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
		block, err = channelDirectoryRestriction(r, source.Scope, write)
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
			memberAllowsTool(m, domain.ToolSubmitResult) && nodes.workerAvailable(project.NodeID, m)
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

func admissionLimit(p domain.Policy) int {
	if p.MaxAdmissions > 0 {
		return p.MaxAdmissions
	}
	return 4
}

func explicitChatAuthority(r domain.Reader, source domain.Message, p domain.Policy, task chatTaskCandidate, workers []domain.Member) (bool, []domain.ID, error) {
	text := strings.TrimSpace(source.Content)
	directive, _, _ := strings.Cut(text, "\n")
	if end := strings.IndexAny(directive, "。；;！？?!"); end >= 0 {
		directive = directive[:end]
	}
	words := directoryQuotes.ReplaceAllString(directive, " ")
	if len(workers) != 1 || task.directoryBlock != "" || task.sources.AcceptanceMessageID == "" ||
		source.WorkHold || explicitDiscussionOnly(text) || isProgressOnly(text) || !explicitWorkDirective(words) {
		return false, nil, nil
	}
	active, err := r.ActiveTasks(source.Scope)
	if err != nil || len(active) >= admissionLimit(p) {
		return false, nil, err
	}
	if task.operation == domain.TextWork {
		return true, nil, nil
	}
	write := task.operation == domain.WorkspaceWrite
	if directoryLimitReason(explicitDirectoryLimit(text), write, "本次请求") != "" || !namesRequestedDirectory(directive, task.target) {
		return false, nil, nil
	}
	if write && !slices.ContainsFunc([]string{"写入", "修改", "改动", "编辑"}, func(part string) bool { return strings.Contains(words, part) }) {
		return false, nil, nil
	}
	grants, err := workspaceGrants(r, source.Scope, workers[0].ID, write)
	if err != nil {
		return false, nil, err
	}
	matched := slices.DeleteFunc(grants, func(g domain.WorkspaceGrant) bool { return !task.target.matches(g) })
	if len(matched) != 1 {
		return false, nil, nil
	}
	return true, []domain.ID{matched[0].ID}, nil
}

func firstWorkDirective(text string) string {
	directive, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	if end := strings.IndexAny(directive, "。；;！？?!"); end >= 0 {
		return directive[:end]
	}
	return directive
}

func explicitWorkDirective(text string) bool {
	for _, prefix := range []string{"授权本次", "本次授权", "这次授权", "允许本次", "本次允许", "这次允许",
		"现在开始修", "现在开始执行", "请开始修", "请开始执行", "请立即执行", "按刚才讨论的开始修", "按刚才讨论的开始执行"} {
		if strings.HasPrefix(text, prefix) {
			return true
		}
	}
	return false
}

func namesRequestedDirectory(text string, target routedDirectory) bool {
	if target.path == "" {
		return false
	}
	if target.projectRoot && (strings.Contains(text, "当前项目目录") || strings.Contains(text, "本项目目录")) {
		return true
	}
	delim := func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune("\"'“”`《》（）()，,：:", r)
	}
	for pos := strings.Index(text, target.path); pos >= 0; {
		start := pos
		end := pos + len(target.path)
		left, _ := utf8.DecodeLastRuneInString(text[:start])
		right, _ := utf8.DecodeRuneInString(text[end:])
		if (start == 0 || delim(left)) && (end == len(text) || delim(right)) {
			return true
		}
		next := strings.Index(text[end:], target.path)
		if next < 0 {
			break
		}
		pos = end + next
	}
	return false
}
