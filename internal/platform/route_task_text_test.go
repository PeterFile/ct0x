package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestTaskGoalAloneDoesNotGrantAuthority(t *testing.T) {
	f := newFixture(t)
	if _, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "   "}, key("blank goal")); !errors.Is(err, domain.Invalid) {
		t.Fatalf("空白目标应被拒绝，得到 %v", err)
	}
	task, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "核对导出字段"}, key("title only"))
	if err != nil {
		t.Fatal(err)
	}
	saved, err := f.s.Task(f.ctx, f.scope, task.ID)
	if err != nil || saved.Title != "核对导出字段" || saved.Requirement != "" || saved.Assignment != nil || saved.Mandate != nil {
		t.Fatalf("只填目标应只登记任务，得到 %+v，错误 %v", saved, err)
	}
}

func TestExplicitChatWorkNeedsNoSupplementalRequirement(t *testing.T) {
	f := newFixture(t)
	worker := f.member(t, "导出开发", domain.Permanent)
	out := f.routedMessage(t, domain.MessageInput{Content: "请开始执行导出字段核对。"}, key("start by goal"),
		fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: "核对导出字段", SpeakerNames: []string{worker.Name}})
	if out.Task == nil || out.Decision != nil || out.Task.Requirement != "" {
		t.Fatalf("明确开工无需补充要求，得到 %+v", out)
	}
	saved, err := f.s.Task(f.ctx, f.scope, out.Task.ID)
	if err != nil || saved.Mandate == nil || saved.Mandate.OriginMessageID != out.Message.ID ||
		saved.Mandate.AuthorityKind != domain.ExplicitAuthority || saved.Mandate.Requirement != "" ||
		saved.AssigneeMemberID != worker.ID {
		t.Fatalf("应仅按这次原话授权文字任务，得到 %+v，错误 %v", saved, err)
	}
}

func TestRoutedTaskTextSnapshotsCurrentRequirement(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "样本报告负责人", domain.Permanent)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Enabled: true, AllowPreparation: true}, key("source policy")); err != nil {
		t.Fatal(err)
	}
	const requirement = "每项都要能追溯到原始记录"
	const goal = "整理样本登记表"
	out := f.routedMessage(t, domain.MessageInput{
		Content: "请整理样本。" + requirement,
	}, key("current message requirement"), fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: goal, RequirementQuote: requirement, SpeakerNames: []string{owner.Name}})
	if out.Task == nil || out.Task.Requirement != requirement || !strings.Contains(out.Task.Description, "目标摘要："+goal) {
		t.Fatalf("missing task text snapshot: %+v", out)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		origin, err := r.TaskTextOrigin(f.scope, out.Task.ID)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(origin.TaskTextSources)
		if err != nil || !strings.Contains(string(raw), `"requirement_message_id":"`+string(out.Message.ID)+`"`) ||
			!strings.Contains(string(raw), `"requirement_quote":"`+requirement+`"`) || strings.Contains(string(raw), `"acceptance`) {
			t.Fatalf("补充要求未保留原话来源 %s %v", raw, err)
		}
		if origin.GoalSummary != goal || origin.RequirementMessageID != out.Message.ID ||
			origin.RequirementRevision != out.Message.Sequence || origin.RequirementQuote != requirement {
			t.Errorf("source record did not bind the current local user's message: %+v", origin)
		}
		task, err := r.Task(f.scope, out.Task.ID)
		if err != nil {
			return err
		}
		if task.Mandate == nil || task.Mandate.Requirement != requirement || task.Mandate.Description != out.Task.Description {
			t.Errorf("mandate lost task text snapshot: %+v", task.Mandate)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRoutedTaskTextExcludesOtherChannelAndAgentSources(t *testing.T) {
	const quote = "其他话题的内部审批原话"
	const memberQuote = "Agent 建议的补充要求"
	var selected domain.Message
	f := newFixtureWithRouter(t, testMessageRouter(func(_ context.Context, req routeproposal.Request) (routeproposal.Proposal, error) {
		var input struct {
			TextSources   json.RawMessage `json:"text_sources"`
			RecentContext json.RawMessage `json:"recent_context"`
		}
		if err := json.Unmarshal([]byte(req.Prompt()), &input); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(req.Prompt(), quote) || strings.Contains(string(input.TextSources), memberQuote) ||
			!strings.Contains(string(input.RecentContext), memberQuote) {
			t.Errorf("router did not separate semantic context from local-user sources: %s", req.Prompt())
		}
		return routeproposal.Proposal{
			Intent: routeproposal.NewWork, GoalSummary: "生成本话题报表",
			Requirement: &routeproposal.SupplementalRequirement{MessageID: selected.ID, Quote: selected.Content},
		}, nil
	}), "")
	owner := f.member(t, "任务执行者", domain.Permanent)
	current := f.scope
	other, err := f.s.CreateChannel(f.ctx, f.scope.ProjectID, domain.ChannelInput{Name: "其他频道"}, key("text scope other"))
	if err != nil {
		t.Fatal(err)
	}
	foreignFixture := f
	foreignFixture.scope.ChannelID = other.ID
	foreign := foreignFixture.message(t, domain.MessageInput{Content: quote}, key("foreign requirement")).Message
	var member domain.Message
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		var err error
		member, err = tx.InsertMessage(domain.Message{ID: "member-requirement", Scope: current, SenderID: owner.ID,
			SourceKind: domain.SourceMember, Content: memberQuote, CreatedAt: foreign.CreatedAt})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Enabled: true}, key("text scope policy")); err != nil {
		t.Fatal(err)
	}
	for i, source := range []domain.Message{foreign, member} {
		selected = source
		out := f.routedMessage(t, domain.MessageInput{Content: "请按这次要求汇总"}, key("untrusted "+string(source.ID)), fixtureRouteSpec{Intent: routeproposal.NewWork})
		if out.Task != nil || out.Decision != nil || out.Message.Route == nil || out.Message.Route.Status != domain.MessageRouteUnavailable {
			t.Fatalf("untrusted requirement %d survived engine snapshot validation: %+v", i, out)
		}
	}
}

func TestCreateTaskToolUsesConciseTitleAndPreservesVerbatimRequest(t *testing.T) {
	f := newFixture(t)
	admin := f.member(t, "频道接话人", domain.Permanent)
	owner := f.member(t, "前端开发", domain.Permanent)
	delegate := f.member(t, "前端复核", domain.Permanent)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Enabled: true, AllowPreparation: true, DiscussionBudget: 4}, key("concise title policy")); err != nil {
		t.Fatal(err)
	}
	setChatDefault(t, f, admin.ID, "concise-default")
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	const rawRequest = "请帮我开发一个待办网页前端，需要支持任务增删改查、按状态筛选、本地持久化存储，界面保持简洁响应式并补充基础测试。"
	const wantTitle = "开发待办网页前端"
	source := f.message(t, domain.MessageInput{Content: rawRequest}, key("todo request")).Message
	chat := takeBudgetedDiscussionRuns(t, ready, f.scope, admin)[admin.ID]
	reply, err := f.s.CallMemberTool(f.ctx, chat.id, domain.MemberCall{
		Name:          domain.ToolCreateTask,
		Input:         domain.ToolCreateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "create-todo-ui"}, SourceMessageID: source.ID, Title: wantTitle, AssigneeMemberID: owner.ID},
		PayloadSHA256: key("create-todo-ui").PayloadSHA256,
	})
	if err != nil {
		t.Fatal(err)
	}
	admitted := reply.(domain.MessageResult)
	if admitted.Task == nil || admitted.Decision != nil {
		t.Fatalf("expected admitted task, got %+v", admitted)
	}
	task := *admitted.Task
	if task.Title != wantTitle {
		t.Fatalf("task.Title = %q, want %q", task.Title, wantTitle)
	}
	if !strings.Contains(task.Description, rawRequest) || !strings.Contains(task.Description, "目标摘要："+wantTitle) {
		t.Fatalf("task.Description lost verbatim request or summary: %q", task.Description)
	}
	history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{PageQuery: domain.PageQuery{Limit: 20}})
	if err != nil {
		t.Fatal(err)
	}
	var entry *domain.Message
	for i := range history.Items {
		if history.Items[i].SubareaEntry && history.Items[i].TaskID == task.ID {
			entry = &history.Items[i]
			break
		}
	}
	if entry == nil || entry.Content != "已安排任务："+wantTitle {
		t.Fatalf("main-channel subarea entry did not use concise title: %+v", entry)
	}
	chat.finish <- ""

	var ownerRun budgetedDiscussionRun
	select {
	case ownerRun = <-ready:
		defer func() { ownerRun.finish <- "" }()
	case <-time.After(15 * time.Second):
		t.Fatal("owner run did not start")
	}
	if ownerRun.id.TaskID != task.ID || ownerRun.id.MemberID != owner.ID {
		t.Fatalf("unexpected owner run: %+v", ownerRun.id)
	}
	if !strings.Contains(ownerRun.request.Prompt, rawRequest) {
		t.Fatalf("owner prompt lost verbatim user request: %s", ownerRun.request.Prompt)
	}
	var packet struct {
		ContextState struct {
			Facts []domain.ContextFact `json:"facts"`
		} `json:"context_state"`
	}
	if err := json.Unmarshal([]byte(ownerRun.request.Prompt), &packet); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(packet.ContextState.Facts, func(fact domain.ContextFact) bool {
		return fact.Kind == domain.FactGoal && fact.Content == wantTitle
	}) {
		t.Fatalf("owner goal fact did not match concise title: %+v", packet.ContextState.Facts)
	}

	delegated, err := f.s.CallMemberTool(f.ctx, ownerRun.id, domain.MemberCall{
		Name: domain.ToolDelegateWork,
		Input: domain.ToolDelegateInput{
			ToolWrite:       domain.ToolWrite{IdempotencyKey: "delegate-todo-ui"},
			TaskID:          task.ID,
			DelegationInput: domain.DelegationInput{DelegateMemberID: delegate.ID, Question: "请核对交互边界"},
		},
		PayloadSHA256: key("delegate-todo-ui").PayloadSHA256,
	})
	if err != nil {
		t.Fatal(err)
	}
	d := delegated.(domain.WorkDelegation)
	var delegateRun budgetedDiscussionRun
	select {
	case delegateRun = <-ready:
		defer func() { delegateRun.finish <- "" }()
	case <-time.After(15 * time.Second):
		t.Fatal("delegate run did not start")
	}
	visible := readDelegationPrompt(t, delegateRun.request, d)
	if visible.Title != task.Title {
		t.Fatalf("delegation title = %q, want %q", visible.Title, task.Title)
	}
}

func TestRoutedTaskCompactsVerbatimGoalSummary(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "需求整理负责人", domain.Permanent)
	const rawRequest = "请帮我梳理多 Agent 任务协作需求，列出主频道分流、子区派工和交接的核心约束，并整理成结构化清单。"
	out := f.routedMessage(t, domain.MessageInput{Content: rawRequest}, key("verbatim summary"),
		fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: rawRequest, SpeakerNames: []string{owner.Name}})
	if out.Task == nil || out.Decision != nil {
		t.Fatalf("expected admitted task, got %+v", out)
	}
	const wantTitle = "请帮我梳理多 Agent 任务协作需求"
	if out.Task.Title != wantTitle || utf8.RuneCountInString(out.Task.Title) > 24 {
		t.Fatalf("routed task title = %q (runes=%d), want %q", out.Task.Title, utf8.RuneCountInString(out.Task.Title), wantTitle)
	}
	if !strings.Contains(out.Task.Description, rawRequest) || !strings.Contains(out.Task.Description, "目标摘要："+rawRequest) {
		t.Fatalf("routed task description lost verbatim request: %q", out.Task.Description)
	}
	run := startOfflineTask(t, f, out.Task.ID)
	if !strings.Contains(run.request.Prompt, rawRequest) {
		t.Fatalf("owner prompt lost verbatim user request: %s", run.request.Prompt)
	}
}

func TestConciseTitleAcrossObjectiveAndChooseOwner(t *testing.T) {
	const rawObjective = "目标：请先梳理多 Agent 协同派工的边界条件，覆盖主频道讨论、子区交接与并发恢复，再输出实施方案。"
	const rawStart = "按刚才讨论的开始做，帮我先拆成可执行任务并落地。"
	const wantTitle = "梳理多 Agent 任务协作需求"
	var objectiveID domain.ID
	f := newFixtureWithRouter(t, testMessageRouter(func(_ context.Context, _ routeproposal.Request) (routeproposal.Proposal, error) {
		return routeproposal.Proposal{
			Intent:             routeproposal.NewWork,
			GoalSummary:        wantTitle,
			ObjectiveMessageID: objectiveID,
		}, nil
	}), "")
	first := f.member(t, "执行甲", domain.Permanent)
	second := f.member(t, "执行乙", domain.Permanent)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Enabled: true, AllowPreparation: true, DiscussionBudget: 4}, key("choose owner policy")); err != nil {
		t.Fatal(err)
	}
	objective := f.message(t, domain.MessageInput{Content: rawObjective, RecipientMemberIDs: []domain.ID{"unavailable-member"}}, key("objective msg")).Message
	objectiveID = objective.ID
	out := f.routedMessage(t, domain.MessageInput{Content: rawStart, ReplyToMessageID: objective.ID}, key("choose owner start"), fixtureRouteSpec{})
	if out.Task != nil || out.Decision == nil || out.Decision.Question.Action != domain.ChooseOwner || out.Decision.Question.RequestedTask == nil {
		t.Fatalf("expected choose_owner decision, got %+v", out)
	}
	requested := out.Decision.Question.RequestedTask
	if requested.Title != wantTitle || !strings.Contains(requested.Description, rawObjective) || !strings.Contains(requested.Description, rawStart) {
		t.Fatalf("choose_owner requested task lost concise title or verbatim texts: %+v", requested)
	}
	choice := 0
	for i, opt := range out.Decision.Question.Options {
		if opt.MemberID == first.ID {
			choice = i
			break
		}
	}
	if _, err := f.s.AnswerDecision(f.ctx, out.Decision.ID, domain.AnswerInput{Version: out.Decision.Version, OptionIndex: &choice}, key("approve choose owner")); err != nil {
		t.Fatalf("choose_owner approval failed checkApprovedTaskText: %v", err)
	}
	tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{Limit: 10})
	if err != nil || len(tasks.Items) != 1 {
		t.Fatalf("tasks = %+v, %v", tasks, err)
	}
	task := tasks.Items[0]
	if task.Title != wantTitle || task.AssigneeMemberID != first.ID ||
		!strings.Contains(task.Description, rawObjective) || !strings.Contains(task.Description, rawStart) {
		t.Fatalf("approved task did not keep concise title and verbatim texts: %+v", task)
	}
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	var ownerRun budgetedDiscussionRun
	select {
	case ownerRun = <-ready:
		defer func() { ownerRun.finish <- "" }()
	case <-time.After(15 * time.Second):
		t.Fatal("approved choose_owner task did not start")
	}
	if !strings.Contains(ownerRun.request.Prompt, rawObjective) || !strings.Contains(ownerRun.request.Prompt, rawStart) {
		t.Fatalf("owner prompt lost verbatim objective or request: %s", ownerRun.request.Prompt)
	}
	delegated, err := f.s.CallMemberTool(f.ctx, ownerRun.id, domain.MemberCall{
		Name: domain.ToolDelegateWork,
		Input: domain.ToolDelegateInput{
			ToolWrite:       domain.ToolWrite{IdempotencyKey: "delegate-choose-owner"},
			TaskID:          task.ID,
			DelegationInput: domain.DelegationInput{DelegateMemberID: second.ID, Question: "请检查边界恢复逻辑"},
		},
		PayloadSHA256: key("delegate-choose-owner").PayloadSHA256,
	})
	if err != nil {
		t.Fatal(err)
	}
	d := delegated.(domain.WorkDelegation)
	var delegateRun budgetedDiscussionRun
	select {
	case delegateRun = <-ready:
		defer func() { delegateRun.finish <- "" }()
	case <-time.After(15 * time.Second):
		t.Fatal("delegate run did not start")
	}
	visible := readDelegationPrompt(t, delegateRun.request, d)
	if visible.Title != wantTitle {
		t.Fatalf("choose_owner delegation title = %q, want %q", visible.Title, wantTitle)
	}
}

func TestManualCreateTaskAndSubareaPreserveExplicitTitles(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "负责人", domain.Permanent)
	setChatDefault(t, f, owner.ID, "manual-default")
	const explicitTitle = "用户手工输入的完整任务标题，超过二十四个字符也不应被自动截断"
	manualTask, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: explicitTitle}, key("manual task"))
	if err != nil || manualTask.Title != explicitTitle {
		t.Fatalf("CreateTask altered explicit title: %+v, %v", manualTask, err)
	}
	manualSubarea, err := f.s.CreateSubarea(f.ctx, f.scope, domain.SubareaInput{TaskInput: domain.TaskInput{Title: explicitTitle}}, key("manual subarea"))
	if err != nil || manualSubarea.Title != explicitTitle {
		t.Fatalf("CreateSubarea altered explicit title: %+v, %v", manualSubarea, err)
	}
}
