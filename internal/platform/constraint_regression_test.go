package platform_test

import (
	"context"
	"net/http"
	"slices"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestTaskWriteRechecksTypedGroupedConstraint(t *testing.T) {
	f := newFixture(t)
	api := libraryAPI(t, f)
	scope, task, _ := ordinaryChatWriteTask(t, f, api)
	path := channelAPI(scope) + "/tasks/" + string(task.ID)
	const restriction = "(不要修改文件，只提交方案)"
	input := libraryResponse[domain.TaskWorkInput](t, libraryRequest(t, api, http.MethodPost, path+"/work-inputs", "grouped-constraint", "",
		domain.WorkInput{Content: "更新执行约束", Constraint: restriction, DirectoryLimit: domain.WorkReadOnly}), http.StatusCreated)
	if input.Constraint != restriction || input.TaskRevision != task.Revision+1 {
		t.Fatalf("grouped constraint not preserved in the new task revision: %+v", input)
	}
	reopenFixture(t, &f)
	result := libraryRequest(t, libraryAPI(t, f), http.MethodPost, path+"/attempts", "start-under-grouped-constraint", "", domain.AttemptInput{})
	t.Logf("start after reopening task with typed grouped constraint returned HTTP %d", result.Code)
	if result.Code != http.StatusPreconditionFailed {
		t.Errorf("start under grouped constraint returned HTTP %d, want 412: %s", result.Code, result.Body.String())
	}
}

func startOfflineTask(t *testing.T, f fixture, task domain.ID) taskRun {
	t.Helper()
	running := make(chan taskRun, 1)
	finish := make(chan struct{})
	t.Cleanup(func() { close(finish) })
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at}
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
			return receipt, err
		}
		identity, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil || identity.TaskID != task {
			return receipt, err
		}
		running <- taskRun{request: req, identity: identity}
		select {
		case <-finish:
		case <-ctx.Done():
		}
		return receipt, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case run := <-running:
		return run
	case <-time.After(4 * time.Second):
		t.Fatal("task did not reach the offline provider")
		return taskRun{}
	}
}

func TestExistingTaskKeepsAdditionalConstraintsUntilReplacement(t *testing.T) {
	const deny = "约束：禁止修改任何文件"
	const supplement = "补充约束：输出用中文"
	const replacement = "允许修改文件，只限原来授权的配置目录"
	for _, route := range []string{"chat", "work-inputs", "work-inputs-content"} {
		t.Run(route, func(t *testing.T) {
			f := newFixture(t)
			api := libraryAPI(t, f)
			scope, task, _ := ordinaryChatWriteTask(t, f, api)
			channel := channelAPI(scope)
			taskPath := channel + "/tasks/" + string(task.ID)
			post := func(id, content string, limit routeproposal.DirectoryLimit) domain.Message {
				t.Helper()
				routed := routeFixtureAPI(f, api, fixtureRouteSpec{Intent: routeproposal.AddConstraint, Limit: limit})
				return libraryResponse[domain.MessageResult](t, libraryRequest(t, routed, http.MethodPost, channel+"/messages", id, "",
					domain.MessageInput{Content: content, TaskID: task.ID}), http.StatusCreated).Message
			}
			input := func(id, content, constraint string, mode domain.WorkConstraintMode, limit domain.WorkDirectoryLimit) domain.TaskWorkInput {
				t.Helper()
				return libraryResponse[domain.TaskWorkInput](t, libraryRequest(t, api, http.MethodPost, taskPath+"/work-inputs", id, "",
					domain.WorkInput{Content: content, Constraint: constraint, ConstraintMode: mode, DirectoryLimit: limit}), http.StatusCreated)
			}
			first := post("deny", deny, routeproposal.ReadOnly)
			var second domain.ID
			switch route {
			case "chat":
				second = post("supplement", supplement, routeproposal.Unchanged).ID
			case "work-inputs":
				second = input("supplement", "追加验收格式", supplement, domain.AppendWorkConstraint, domain.WorkDirectoryUnchanged).SourceMessageID
			case "work-inputs-content":
				raw := input("visible-text", supplement, "", "", "")
				if raw.Constraint != "" || raw.TaskRevision != task.Revision+1 {
					t.Fatalf("untyped work input changed the current constraints: %+v", raw)
				}
				second = input("supplement", supplement, supplement, domain.AppendWorkConstraint, domain.WorkDirectoryUnchanged).SourceMessageID
			}
			reopenFixture(t, &f)
			api = libraryAPI(t, f)
			facts := func() []domain.ContextFact {
				t.Helper()
				return taskContextFacts(t, f, scope, task.ID)
			}
			check := func(facts []domain.ContextFact, id domain.ID, content string, revision int64) {
				t.Helper()
				if !slices.ContainsFunc(facts, func(fact domain.ContextFact) bool {
					return fact.TaskID == task.ID && fact.TaskRevision == revision && fact.Kind == domain.FactConstraint &&
						fact.Content == content && fact.SourceMessageID == id && fact.Scope == scope
				}) {
					t.Errorf("task revision %d is missing current source-backed constraint %q", revision, content)
				}
			}
			current := facts()
			check(current, first.ID, deny, task.Revision+2)
			check(current, second, supplement, task.Revision+2)
			attempt := libraryRequest(t, api, http.MethodPost, taskPath+"/attempts", "blocked-revision", "", domain.AttemptInput{})
			t.Logf("start after supplement via %s returned HTTP %d", route, attempt.Code)
			if attempt.Code != http.StatusPreconditionFailed {
				t.Errorf("start after supplement returned HTTP %d, want 412: %s", attempt.Code, attempt.Body.String())
			}

			newConstraint := replacement
			replaced := input("replace", "确认更新约束", newConstraint, domain.ReplaceWorkConstraint, domain.WorkDirectoryUnchanged).SourceMessageID
			current = facts()
			check(current, replaced, newConstraint, task.Revision+3)
			if slices.ContainsFunc(current, func(fact domain.ContextFact) bool {
				return fact.TaskID == task.ID && (fact.SourceMessageID == first.ID || fact.SourceMessageID == second)
			}) {
				t.Error("explicit replacement kept constraints from the previous revision")
			}
			if !slices.ContainsFunc(current, func(fact domain.ContextFact) bool {
				return fact.TaskID == task.ID && fact.TaskRevision == task.Revision+3 && fact.Kind == domain.FactGoal
			}) {
				t.Error("constraint changes lost the task goal")
			}
			allowed := libraryRequest(t, api, http.MethodPost, taskPath+"/attempts", "explicitly-replaced-restriction", "", domain.AttemptInput{})
			t.Logf("start after explicit replacement returned HTTP %d", allowed.Code)
			libraryResponse[domain.Attempt](t, allowed, http.StatusCreated)
		})
	}
}

func TestChatDoesNotBeginWorkFromParentheticalExample(t *testing.T) {
	f := newFixture(t)
	api := libraryAPI(t, f)
	worker := f.member(t, "配置负责人", domain.Permanent)
	_ = writeGrant(t, f, worker.ID, "directory")
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true,
		AllowPreparation: true, AllowAutoText: true, AllowWorkspaceChanges: true}, key("policy")); err != nil {
		t.Fatal(err)
	}
	goal := f.message(t, domain.MessageInput{Content: "目标：修改文件恢复默认值"}, key("goal")).Message
	const content = "说明（仅举例。按刚才讨论的开始做。尚未批准）"
	sent := libraryResponse[domain.MessageResult](t, libraryRequest(t, api, http.MethodPost, channelAPI(f.scope)+"/messages", "example", "",
		domain.MessageInput{Content: content, ReplyToMessageID: goal.ID}), http.StatusCreated)
	if sent.Task != nil || sent.Decision != nil || sent.Message.Content != content {
		t.Errorf("example was treated as a work instruction: task=%t, decision=%t", sent.Task != nil, sent.Decision != nil)
	}
}

func TestLinkedTaskConstraintCannotBeBypassedBySupplement(t *testing.T) {
	f := newFixture(t)
	api := libraryAPI(t, f)
	scope, task, _ := ordinaryChatWriteTask(t, f, api)
	path := channelAPI(scope) + "/tasks/" + string(task.ID)
	prohibition := domain.WorkInput{Content: "禁止修改任何文件", Constraint: "禁止修改任何文件", DirectoryLimit: domain.WorkReadOnly}
	libraryResponse[domain.TaskWorkInput](t, libraryRequest(t, api, http.MethodPost, path+"/work-inputs", "restrict-task", "", prohibition),
		http.StatusCreated)
	const supplement = "补充约束：输出用中文"
	extra := domain.WorkInput{Content: supplement, Constraint: supplement, ConstraintMode: domain.AppendWorkConstraint, DirectoryLimit: domain.WorkDirectoryUnchanged}
	update := libraryRequest(t, api, http.MethodPost, path+"/work-inputs", "supplement-task", "", extra)
	start := libraryRequest(t, api, http.MethodPost, path+"/attempts", "start-task", "", domain.AttemptInput{})
	t.Logf("supplement returned HTTP %d, start returned HTTP %d", update.Code, start.Code)
	if update.Code != http.StatusCreated || start.Code != http.StatusPreconditionFailed {
		t.Errorf("appending a task requirement must leave the previous no-write restriction in force")
	}
}

func TestPreauthorizedSplitInheritsAllCurrentTaskConstraints(t *testing.T) {
	f := newFixture(t)
	api := libraryAPI(t, f)
	first := f.member(t, "初始负责人", domain.Temporary)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.ReadOnlyCollab, Enabled: true,
		AllowPreparation: true, AllowAutoText: true}, key("split policy")); err != nil {
		t.Fatal(err)
	}
	parent := f.routedMessage(t, domain.MessageInput{Content: "请整理样本报告"}, key("parent"),
		fixtureRouteSpec{Intent: routeproposal.NewWork, SpeakerNames: []string{first.Name}})
	if parent.Task == nil || parent.Decision != nil {
		t.Fatalf("parent task was not admitted: %+v", parent)
	}
	scope := parent.Message.Scope
	postConstraint := func(content string) domain.Message {
		t.Helper()
		return f.routedMessage(t, domain.MessageInput{Content: content, TaskID: parent.Task.ID}, key(content),
			fixtureRouteSpec{Intent: routeproposal.AddConstraint}).Message
	}
	old := postConstraint("补充约束：报告采用旧版格式")
	const prohibitionText = "禁止修改任何文件"
	changed, err := f.s.AddWorkInput(f.ctx, scope, parent.Task.ID, domain.WorkInput{Content: prohibitionText, Constraint: prohibitionText,
		ConstraintMode: domain.ReplaceWorkConstraint, DirectoryLimit: domain.WorkReadOnly}, key("replace parent constraint"))
	if err != nil {
		t.Fatal(err)
	}
	var prohibition domain.Message
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		var err error
		prohibition, err = r.Message(scope, changed.SourceMessageID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	supplement := postConstraint("补充约束：输出用中文")
	later := postConstraint("补充要求：列出样本来源")
	worker := f.member(t, "接手负责人", domain.Permanent)
	if _, err := f.s.LeaveMember(f.ctx, f.scope, first.ID, key("leave")); err != nil {
		t.Fatal(err)
	}
	pending, err := f.s.PendingDecisions(f.ctx, scope, domain.PageQuery{})
	if err != nil || len(pending.Items) != 1 || pending.Items[0].Kind != domain.HandoverDecision {
		t.Fatalf("missing handover decision: %+v, %v", pending.Items, err)
	}
	d := pending.Items[0]
	if _, err := f.s.AnswerDecision(f.ctx, d.ID, domain.AnswerInput{Version: d.Version, MemberID: worker.ID}, key("approve latest revision")); err != nil {
		t.Fatal(err)
	}
	run := startOfflineTask(t, f, parent.Task.ID)
	child, err := policyMCP[domain.Task](t, api, run.request.MCPToken, domain.ToolCreateTask, domain.ToolCreateTaskInput{
		ToolWrite: domain.ToolWrite{IdempotencyKey: "split"}, Title: "核对样本", Acceptance: "列出引用",
	})
	if err != nil || child.ID == "" || child.WorkspaceWrite {
		t.Fatalf("authorized preparation failed: %+v, %v", child, err)
	}
	facts := taskContextFacts(t, f, scope, child.ID)
	for _, source := range []domain.Message{prohibition, supplement, later} {
		if !slices.ContainsFunc(facts, func(fact domain.ContextFact) bool {
			return fact.TaskID == child.ID && fact.TaskRevision == child.Revision && fact.Kind == domain.FactConstraint &&
				fact.SourceMessageID == source.ID && fact.SourceSequence == source.Sequence && fact.Content == source.Content
		}) {
			t.Errorf("split lost confirmed constraint %q", source.Content)
		}
	}
	if slices.ContainsFunc(facts, func(fact domain.ContextFact) bool {
		return fact.TaskID == child.ID && fact.SourceMessageID == old.ID
	}) {
		t.Error("split inherited an explicitly replaced constraint")
	}
}
