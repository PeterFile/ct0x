package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestChatStartsWithAllConfirmedConstraints(t *testing.T) {
	const original, updated = "当前配置", "默认配置"
	const goal = "目标：修改文件恢复默认值"
	const namedGoal = "目标：修改文件 settings.json 恢复默认值。"
	const localPath = "导出 配置.json"
	const localGoal = "目标：修改文件 `" + localPath + "` 恢复默认值。"
	const deny = "约束：禁止修改任何文件"
	const supplement = "补充约束：输出用中文"
	for _, tc := range []struct {
		name, objective, path string
		old, current          []string
		many, write           bool
	}{
		{name: "plain", objective: goal, current: []string{deny}},
		{name: "named file", objective: namedGoal, current: []string{"约束：禁止修改文件 settings.json。"}},
		{name: "inline filename and code", objective: namedGoal, current: []string{"约束：不得更改 `settings.json` 及代码。"}},
		{name: "localized inline filename", objective: localGoal, path: localPath, current: []string{"约束：禁止修改文件 `" + localPath + "`。"}},
		{name: "affirmative localized goal", objective: localGoal, path: localPath, write: true},
		{name: "reported named prohibition", objective: namedGoal, current: []string{"约束：上次有人说，禁止修改文件 settings.json。"}, write: true},
		{name: "conditional named prohibition", objective: namedGoal, current: []string{"约束：禁止修改文件 settings.json 时先找负责人。"}, write: true},
		{name: "affirmative named goal", objective: namedGoal, write: true},
		{name: "additive", objective: goal, current: []string{deny, supplement}},
		{name: "beyond old slots and recent history", objective: goal, current: []string{deny, supplement}, many: true},
		{name: "grouped constraint", objective: goal, current: []string{"约束：（不要修改文件，只提交方案）"}},
		{name: "ASCII grouped constraint", objective: goal, current: []string{"补充约束：(禁止修改任何代码，只提交方案)。"}},
		{name: "grouped constraint with nested explanation", objective: goal, current: []string{"约束：（禁止修改文件（包括本地配置），只提交方案）。"}},
		{name: "full-width", objective: goal, current: []string{deny + "（包括配置文件）"}},
		{name: "ascii with nesting", objective: goal, current: []string{deny + "(包括配置文件, 例如 settings.txt (本地))"}},
		{name: "current constraints after prior discussion", objective: goal, old: []string{deny, supplement},
			current: []string{"修改约束：允许修改文件", "补充要求：保留操作日志"}, write: true},
		{name: "directive inside explanation", objective: "目标：整理方案（备选，(仅供讨论)，请修改文件恢复默认值）"},
		{name: "affirmative directive after explanation", objective: "目标：整理方案（仅供核对），请修改文件恢复默认值", write: true},
		{name: "affirmative goal", objective: goal, write: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			api := libraryAPI(t, f)
			worker := f.member(t, "配置负责人", domain.Permanent)
			grant := fixtureProjectDirectoryGrant(t, f, worker.ID, domain.ReadWrite, "configuration directory")
			path := tc.path
			if path == "" {
				path = "settings.json"
			}
			file := filepath.Join(grant.Root, path)
			if err := os.WriteFile(file, []byte(original), 0600); err != nil {
				t.Fatal(err)
			}
			channel := channelAPI(f.scope)
			post := func(id string, in domain.MessageInput, spec fixtureRouteSpec) domain.MessageResult {
				t.Helper()
				return libraryResponse[domain.MessageResult](t, libraryRequest(t, routeFixtureAPI(api, spec), http.MethodPost, channel+"/messages", id, "", in), http.StatusCreated)
			}
			goalSpec := fixtureDirectoryRoute(routeproposal.RequestWork, routeproposal.WorkspaceWrite, grant)
			if !tc.write && len(tc.current) == 0 {
				goalSpec = fixtureRouteSpec{Intent: routeproposal.RequestWork, Limit: routeproposal.ReadOnly}
			}
			objectiveResult := post("goal", domain.MessageInput{Content: tc.objective}, goalSpec)
			if objectiveResult.Task != nil || objectiveResult.Decision == nil {
				t.Fatalf("objective started before explicit authorization: %+v", objectiveResult)
			}
			objective := objectiveResult.Message
			if _, err := f.s.SavePolicy(f.ctx, objective.Scope, domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true,
				AllowPreparation: true, AllowAutoText: true, AllowWorkspaceChanges: true}, key("configuration policy")); err != nil {
				t.Fatal(err)
			}
			thread := string(objective.ThreadID)
			expected := map[domain.ID]domain.ThreadFactKind{objective.ID: domain.ThreadGoal}
			record := func(id, content string, kind domain.ThreadFactKind, limit routeproposal.DirectoryLimit) {
				t.Helper()
				in := domain.MessageInput{Content: content, ThreadID: objective.ThreadID}
				spec := fixtureRouteSpec{Intent: routeproposal.AddConstraint, Limit: limit}
				if kind != domain.ThreadConstraint {
					in.Routing = domain.RoutePublic
				}
				result := post(id, in, spec)
				if result.Task != nil || result.Decision != nil || result.Message.Content != content || result.Message.Scope != objective.Scope {
					t.Fatalf("statement did not stay in the original discussion: %+v", result)
				}
				switch kind {
				case domain.ThreadPlan:
					f.seedThreadFact(t, result.Message, kind, 3)
				case domain.ThreadDecision:
					f.seedThreadFact(t, result.Message, kind, 2)
				}
				expected[result.Message.ID] = kind
			}
			for i, content := range tc.old {
				post(fmt.Sprint("old-", i), domain.MessageInput{Content: content, ThreadID: objective.ThreadID, Routing: domain.RoutePublic}, fixtureRouteSpec{})
			}
			for i, content := range tc.current {
				limit := routeproposal.Unchanged
				if !tc.write && i == 0 {
					limit = routeproposal.ReadOnly
				}
				record(fmt.Sprint("constraint-", i), content, domain.ThreadConstraint, limit)
			}
			if tc.many {
				record("plan", "计划：逐项列出设置", domain.ThreadPlan, routeproposal.Unchanged)
				record("decision", "决定：确认输出格式", domain.ThreadDecision, routeproposal.Unchanged)
				record("must", "必须逐项核对", domain.ThreadConstraint, routeproposal.Unchanged)
				for i := range 13 {
					record(fmt.Sprint("additional-", i), fmt.Sprintf("新增约束：列出第 %d 项设置", i), domain.ThreadConstraint, routeproposal.Unchanged)
				}
			}
			reopenFixture(t, &f)
			api = libraryAPI(t, f)
			facts := libraryResponse[[]domain.ThreadFact](t, libraryRequest(t, api, http.MethodGet, channel+"/threads/"+thread+"/state", "", "", nil), http.StatusOK)
			if len(facts) != len(expected) {
				t.Errorf("reopened state has %d current facts, want %d", len(facts), len(expected))
			}
			for id, kind := range expected {
				historyPath := channel + "/messages?thread_id=" + thread + "&message_id=" + string(id)
				history := libraryResponse[domain.Page[domain.Message]](t, libraryRequest(t, api, http.MethodGet, historyPath, "", "", nil), http.StatusOK)
				if len(history.Items) != 1 || history.Items[0].ID != id {
					t.Errorf("missing raw source message %s", id)
					continue
				}
				source := history.Items[0]
				if !slices.ContainsFunc(facts, func(fact domain.ThreadFact) bool {
					return fact.Scope == objective.Scope && fact.TaskID == "" && fact.Kind == kind && fact.Content == source.Content &&
						fact.SourceMessageID == source.ID && fact.SourceSequence == source.Sequence
				}) {
					t.Errorf("reopened state did not preserve current %s %q", kind, source.Content)
				}
			}
			begin := fixtureRouteSpec{Intent: routeproposal.BeginWork}
			var allowed *domain.WorkspaceGrant
			if tc.write {
				allowed = &grant
			} else {
				if len(tc.current) != 0 {
					denied := post("propose-write-under-constraint", domain.MessageInput{Content: "按刚才讨论的开始做", ThreadID: objective.ThreadID,
						ReplyToMessageID: objective.ID}, begin)
					if denied.Task != nil || denied.Decision == nil || slices.ContainsFunc(denied.Decision.Question.Options, func(option domain.DecisionOption) bool {
						return option.GrantID != "" || option.Effect == "authorize"
					}) {
						t.Fatalf("typed write proposal bypassed the confirmed constraint: %+v", denied)
					}
				}
				begin.Limit = routeproposal.ReadOnly
			}
			result := post("begin", domain.MessageInput{Content: "按刚才讨论的开始做", ThreadID: objective.ThreadID, ReplyToMessageID: objective.ID}, begin)
			task, _ := approveDirectoryFixtureStart(t, api, result, allowed, "confirm-start")
			var grants []domain.ID
			if tc.write {
				grants = []domain.ID{grant.ID}
			}
			if task.WorkspaceWrite != tc.write || !slices.Equal(task.Mandate.GrantIDs, grants) {
				t.Errorf("start workspace_write=%t, mandate grants=%d, want workspace_write=%t, grants=%d",
					task.WorkspaceWrite, len(task.Mandate.GrantIDs), tc.write, len(grants))
			}
			for _, content := range append([]string{tc.objective}, tc.current...) {
				if !strings.Contains(task.Mandate.Description, content) {
					t.Errorf("mandate lost %q", content)
				}
			}

			run := startOfflineTask(t, f, task.ID)
			var prompt struct {
				ThreadState struct {
					Facts []domain.ThreadFact `json:"facts"`
				} `json:"thread_state"`
			}
			if err := json.Unmarshal([]byte(run.request.Prompt), &prompt); err != nil {
				t.Fatal(err)
			}
			for id, kind := range expected {
				if !slices.ContainsFunc(prompt.ThreadState.Facts, func(fact domain.ThreadFact) bool {
					return fact.Kind == kind && fact.SourceMessageID == id && fact.TaskID == ""
				}) {
					t.Errorf("offline provider current state lost %s from %s", kind, id)
				}
			}
			replacement := updated
			published, writeErr := policyMCP[domain.ArtifactVersion](t, api, run.request.MCPToken, domain.ToolPublishArtifact,
				domain.ToolPublishInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "fixture-write"},
					PublishInput: domain.PublishInput{Name: path, Content: &replacement, WriteGrantID: grant.ID, WritePath: path,
						ExpectedHash: key(original).PayloadSHA256}})
			runPath := "/api/v1/me/agent-runs/" + string(run.identity.TurnID)
			log := libraryResponse[domain.AgentRun](t, libraryRequest(t, api, http.MethodGet, runPath, "", "", nil), http.StatusOK)
			disk, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("workspace_write=%t, grants=%d, publish_artifact=%v, operations=%d, %s=%q",
				task.WorkspaceWrite, len(task.Mandate.GrantIDs), writeErr, len(log.Operations), path, disk)
			if tc.write {
				if writeErr != nil || string(disk) != updated || len(log.Operations) != 1 || log.Operations[0].Outcome != domain.OperationDone ||
					log.Operations[0].ID != published.SourceOperationID {
					t.Errorf("authorized write did not update the fixture: %v, %q", writeErr, disk)
				}
			} else if !errors.Is(writeErr, domain.Forbidden) || string(disk) != original || len(log.Operations) != 0 {
				t.Errorf("expected denied write and original fixture bytes: %v, %q", writeErr, disk)
			}
		})
	}
}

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
				routed := routeFixtureAPI(api, fixtureRouteSpec{Intent: routeproposal.AddConstraint, Limit: limit})
				return libraryResponse[domain.MessageResult](t, libraryRequest(t, routed, http.MethodPost, channel+"/messages", id, "",
					domain.MessageInput{ThreadID: scope.ThreadID, Content: content}), http.StatusCreated).Message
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
			facts := func() []domain.ThreadFact {
				t.Helper()
				return libraryResponse[[]domain.ThreadFact](t, libraryRequest(t, api, http.MethodGet,
					channel+"/threads/"+string(scope.ThreadID)+"/state", "", "", nil), http.StatusOK)
			}
			check := func(facts []domain.ThreadFact, id domain.ID, content string, revision int64) {
				t.Helper()
				if !slices.ContainsFunc(facts, func(fact domain.ThreadFact) bool {
					return fact.TaskID == task.ID && fact.TaskRevision == revision && fact.Kind == domain.ThreadConstraint &&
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
			if slices.ContainsFunc(current, func(fact domain.ThreadFact) bool {
				return fact.TaskID == task.ID && (fact.SourceMessageID == first.ID || fact.SourceMessageID == second)
			}) {
				t.Error("explicit replacement kept constraints from the previous revision")
			}
			if !slices.ContainsFunc(current, func(fact domain.ThreadFact) bool {
				return fact.TaskID == task.ID && fact.TaskRevision == task.Revision+3 && fact.Kind == domain.ThreadGoal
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
	goal := f.message(t, domain.MessageInput{Content: "目标：修改文件恢复默认值", Routing: domain.RoutePublic}, key("goal")).Message
	const content = "说明（仅举例。按刚才讨论的开始做。尚未批准）"
	sent := libraryResponse[domain.MessageResult](t, libraryRequest(t, api, http.MethodPost, channelAPI(f.scope)+"/messages", "example", "",
		domain.MessageInput{Content: content, ThreadID: goal.ThreadID}), http.StatusCreated)
	if sent.Task != nil || sent.Decision != nil || sent.Message.Content != content {
		t.Errorf("example was treated as a work instruction: task=%t, decision=%t", sent.Task != nil, sent.Decision != nil)
	}
}

func TestLinkedTaskConstraintCannotBeBypassedBySupplement(t *testing.T) {
	f := newFixture(t)
	api := libraryAPI(t, f)
	scope, task, _ := ordinaryChatWriteTask(t, f, api)
	path := channelAPI(scope) + "/tasks/" + string(task.ID)
	linked := f.publicTopicMessage(t, "新话题：配置变更讨论", "配置变更讨论", "linked topic").Message
	prohibition := domain.WorkInput{ThreadID: linked.ThreadID, Content: "禁止修改任何文件", Constraint: "禁止修改任何文件", DirectoryLimit: domain.WorkReadOnly}
	libraryResponse[domain.TaskWorkInput](t, libraryRequest(t, api, http.MethodPost, path+"/work-inputs", "restrict-from-linked-topic", "", prohibition),
		http.StatusCreated)
	const supplement = "补充约束：输出用中文"
	extra := domain.WorkInput{ThreadID: scope.ThreadID, Content: supplement, Constraint: supplement, ConstraintMode: domain.AppendWorkConstraint, DirectoryLimit: domain.WorkDirectoryUnchanged}
	update := libraryRequest(t, api, http.MethodPost, path+"/work-inputs", "supplement-from-original-topic", "", extra)
	start := libraryRequest(t, api, http.MethodPost, path+"/attempts", "start-from-original-topic", "", domain.AttemptInput{})
	t.Logf("supplement outside current constraint topic: HTTP %d, original topic start: HTTP %d", update.Code, start.Code)
	if update.Code != http.StatusPreconditionFailed || start.Code != http.StatusPreconditionFailed {
		t.Errorf("appending outside the current constraint scope must leave the write blocked")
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
	parent := f.routedMessage(t, domain.MessageInput{Content: "请整理样本报告", RecipientMemberIDs: []domain.ID{first.ID}}, key("parent"),
		fixtureRouteSpec{Intent: routeproposal.RequestWork})
	if parent.Task == nil || parent.Decision != nil {
		t.Fatalf("parent task was not admitted: %+v", parent)
	}
	scope := parent.Message.Scope
	postConstraint := func(content string) domain.Message {
		t.Helper()
		return f.routedMessage(t, domain.MessageInput{ThreadID: scope.ThreadID, Content: content}, key(content),
			fixtureRouteSpec{Intent: routeproposal.AddConstraint}).Message
	}
	old := postConstraint("约束：报告采用旧版格式")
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
	supplement := postConstraint("新增约束：输出用中文")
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
	facts := libraryResponse[[]domain.ThreadFact](t, libraryRequest(t, api, http.MethodGet,
		channelAPI(scope)+"/threads/"+string(scope.ThreadID)+"/state", "", "", nil), http.StatusOK)
	for _, source := range []domain.Message{prohibition, supplement, later} {
		if !slices.ContainsFunc(facts, func(fact domain.ThreadFact) bool {
			return fact.TaskID == child.ID && fact.TaskRevision == child.Revision && fact.Kind == domain.ThreadConstraint &&
				fact.SourceMessageID == source.ID && fact.SourceSequence == source.Sequence && fact.Content == source.Content
		}) {
			t.Errorf("split lost confirmed constraint %q", source.Content)
		}
	}
	if slices.ContainsFunc(facts, func(fact domain.ThreadFact) bool {
		return fact.TaskID == child.ID && fact.SourceMessageID == old.ID
	}) {
		t.Error("split inherited an explicitly replaced constraint")
	}
}
