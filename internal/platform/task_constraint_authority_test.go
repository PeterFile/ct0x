package platform_test

import (
	"context"
	"errors"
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

func fixtureProjectDirectoryGrant(t *testing.T, f fixture, member domain.ID, access domain.GrantScope, id string) domain.WorkspaceGrant {
	t.Helper()
	project, err := f.s.Project(f.ctx, f.scope.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.MkdirTemp(project.RootPath, "fixture-grant-")
	if err != nil {
		t.Fatal(err)
	}
	grant, err := f.s.SaveGrant(f.ctx, f.scope, "", domain.GrantInput{MemberID: member, Root: root, Scope: access}, key(id))
	if err != nil {
		t.Fatal(err)
	}
	return grant
}

func fixtureDirectoryRoute(intent routeproposal.Intent, need routeproposal.WorkspaceNeed, grant domain.WorkspaceGrant) fixtureRouteSpec {
	return fixtureRouteSpec{Intent: intent, Need: need, Target: routeproposal.CandidateRoot, RootLabel: filepath.Base(grant.ResolvedRoot)}
}

func approveDirectoryFixtureStart(t *testing.T, api *http.Server, sent domain.MessageResult, grant *domain.WorkspaceGrant, id string) (domain.TaskDetails, domain.Decision) {
	t.Helper()
	decision := sent.Decision
	if sent.Task != nil || decision == nil || decision.Kind != domain.AuthorizationDecision || decision.SourceMessageID != sent.Message.ID {
		t.Fatalf("start did not await human authorization for its own source: %+v", sent)
	}
	choice := slices.IndexFunc(decision.Question.Options, func(option domain.DecisionOption) bool {
		return option.Effect == "authorize" && option.GrantID == ""
	})
	if grant != nil {
		choice = grantDecisionChoice(t, decision, *grant)
	}
	if choice < 0 {
		t.Fatalf("no applicable one-time authorization: %+v", decision.Question.Options)
	}
	answered := libraryResponse[domain.Decision](t, libraryRequest(t, api, http.MethodPost, "/api/v1/me/decisions/"+string(decision.ID)+"/answer",
		id, "", domain.AnswerInput{Version: decision.Version, OptionIndex: &choice}), http.StatusOK)
	scope := sent.Message.Scope
	channel := channelAPI(scope)
	tasks := libraryResponse[domain.Page[domain.Task]](t, libraryRequest(t, api, http.MethodGet,
		channel+"/tasks?thread_id="+string(scope.ThreadID), "", "", nil), http.StatusOK)
	if len(tasks.Items) != 1 {
		t.Fatalf("approval produced %d tasks in its thread, want 1", len(tasks.Items))
	}
	work := libraryResponse[domain.TaskDetails](t, libraryRequest(t, api, http.MethodGet, channel+"/tasks/"+string(tasks.Items[0].ID), "", "", nil), http.StatusOK)
	if work.Mandate == nil || work.Mandate.OriginMessageID != answered.AnswerMessageID || work.Mandate.AuthorityKind != domain.ExplicitAuthority ||
		work.ThreadID != scope.ThreadID {
		t.Fatalf("task did not bind the explicit approval and thread: %+v", work)
	}
	return work, answered
}

func ordinaryChatWriteTask(t *testing.T, f fixture, api *http.Server) (domain.Scope, domain.TaskDetails, domain.WorkspaceGrant) {
	t.Helper()
	worker := f.member(t, "配置负责人", domain.Permanent)
	grant := fixtureProjectDirectoryGrant(t, f, worker.ID, domain.ReadWrite, "ordinary chat directory")
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true,
		AllowPreparation: true, AllowAutoText: true, AllowWorkspaceChanges: true}, key("ordinary chat write policy")); err != nil {
		t.Fatal(err)
	}
	request := libraryResponse[domain.MessageResult](t, libraryRequest(t, routeFixtureAPI(api, fixtureDirectoryRoute(routeproposal.RequestWork, routeproposal.WorkspaceWrite, grant)),
		http.MethodPost, channelAPI(f.scope)+"/messages", "ordinary-write-request", "",
		domain.MessageInput{Content: "请修改文件配置。", Routing: domain.RouteDefault}), http.StatusCreated)
	if request.Task == nil || request.Decision != nil {
		t.Fatal("ordinary chat did not admit the initial write task")
	}
	scope := request.Message.Scope
	task, err := f.s.Task(f.ctx, scope, request.Task.ID)
	if err != nil || !task.WorkspaceWrite || task.Mandate == nil || task.Assignment == nil || task.Mandate.AuthorityKind != domain.PolicyAuthority ||
		!slices.Equal(task.Mandate.GrantIDs, []domain.ID{grant.ID}) || task.Assignment.MemberID != worker.ID {
		t.Fatalf("initial task did not have an automatically authorized workspace grant: %+v, %v", task, err)
	}
	return scope, task, grant
}

var ordinaryChatNoWriteConstraints = []struct{ name, content string }{
	{"full-prohibition", "约束：禁止修改任何文件，只提交方案。"},
	{"joined-objects", "约束：禁止修改文件和代码"},
	{"plain", "约束：不要修改文件"},
	{"supplemental", "补充约束：不要修改文件"},
	{"additional", "新增约束：不要修改文件"},
	{"prior-approval", "约束：仅在收到我的批准后才可写入文件。"},
	{"pending-gate", "约束：实际变更须等我确认后才可以修改文件以恢复默认值。"},
	{"write-guard", "约束：工作区文件哪怕一个字也不许更改。"},
}

func TestOrdinaryChatPersistsStandaloneConstraintsBeforeStarting(t *testing.T) {
	const goal = "目标：修改文件恢复默认值"
	for _, tc := range []struct {
		name, content string
		routing       domain.Routing
	}{
		{"plain", "约束：禁止修改任何文件", domain.RouteDefault},
		{"joined-objects", "约束：禁止修改文件和代码", domain.RouteDefault},
		{"joined-actions", "约束：请勿编辑或替换任何工作区文件、源代码及目录。", domain.RouteDefault},
		{"qualified-objects", "约束：不要修改文件和代码中的默认配置，包括本地配置。", domain.RouteDefault},
		{"elaborated-attributes", "约束：禁止修改文件和代码中的数据校验逻辑。", domain.RouteDefault},
		{"plain-ascii", "  约束: 禁止修改任何文件  ", domain.RouteDefault},
		{"must", "必须禁止修改任何文件", domain.RouteDefault},
		{"supplemental", "补充约束：禁止修改任何文件", domain.RouteDefault},
		{"attention in supplemental constraint", "补充约束：注意：不要写入文件。", domain.RouteDefault},
		{"additional", "新增约束 禁止修改任何文件", domain.RouteDefault},
		{"supplemental-requirement", "补充要求: 禁止修改任何文件", domain.RouteDefault},
		{"revised", "修改约束：禁止修改任何文件", domain.RouteDefault},
		{"changed-requirement", "要求变更 禁止修改任何文件", domain.RouteDefault},
		{"supplemental-public", "补充约束：禁止修改任何文件", domain.RoutePublic},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			api := libraryAPI(t, f)
			worker := f.member(t, "配置负责人", domain.Permanent)
			grant := fixtureProjectDirectoryGrant(t, f, worker.ID, domain.ReadWrite, "configuration directory")
			channel := channelAPI(f.scope)
			post := func(id string, in domain.MessageInput, spec fixtureRouteSpec) domain.MessageResult {
				t.Helper()
				return libraryResponse[domain.MessageResult](t, libraryRequest(t, routeFixtureAPI(api, spec), http.MethodPost, channel+"/messages", id, "", in), http.StatusCreated)
			}
			writeGoal := fixtureDirectoryRoute(routeproposal.RequestWork, routeproposal.WorkspaceWrite, grant)
			objective := post("goal", domain.MessageInput{Content: goal}, writeGoal)
			scope := objective.Message.Scope
			if objective.Task != nil || scope.ThreadID == "" {
				t.Fatalf("goal proposed work before authorization: %+v", objective)
			}
			if _, err := f.s.SavePolicy(f.ctx, scope, domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true,
				AllowPreparation: true, AllowAutoText: true, AllowWorkspaceChanges: true}, key("configuration policy")); err != nil {
				t.Fatal(err)
			}
			constraintSpec := fixtureRouteSpec{Intent: routeproposal.AddConstraint, Limit: routeproposal.ReadOnly}
			if tc.routing == domain.RoutePublic {
				published := post("visible-constraint", domain.MessageInput{Content: tc.content, ThreadID: scope.ThreadID, Routing: domain.RoutePublic}, constraintSpec)
				facts, err := f.s.ThreadState(f.ctx, scope)
				if err != nil || published.Message.Route != nil || published.Message.Content != tc.content || slices.ContainsFunc(facts, func(fact domain.ThreadFact) bool {
					return fact.SourceMessageID == published.Message.ID
				}) {
					t.Fatalf("only-public message incorrectly changed confirmed constraints: %+v, %v", published, err)
				}
			}
			confirmed := post("constraint", domain.MessageInput{Content: tc.content, ThreadID: scope.ThreadID}, constraintSpec)
			if confirmed.Task != nil || confirmed.Decision != nil || confirmed.Message.Content != tc.content || confirmed.Message.Scope != scope {
				t.Fatalf("standalone constraint did not stay in the original discussion: %+v", confirmed)
			}
			reopenFixture(t, &f)
			api = libraryAPI(t, f)
			thread := string(scope.ThreadID)
			facts := libraryResponse[[]domain.ThreadFact](t, libraryRequest(t, api, http.MethodGet, channel+"/threads/"+thread+"/state", "", "", nil), http.StatusOK)
			durable := slices.ContainsFunc(facts, func(fact domain.ThreadFact) bool {
				return fact.Scope == scope && fact.TaskID == "" && fact.Kind == domain.ThreadConstraint && fact.Content == tc.content &&
					fact.SourceMessageID == confirmed.Message.ID && fact.SourceSequence == confirmed.Message.Sequence
			})
			if !durable {
				t.Errorf("reopened thread has no confirmed constraint for %q: %+v", tc.content, facts)
			}
			historyPath := channel + "/messages?thread_id=" + thread + "&message_id=" + string(confirmed.Message.ID)
			history := libraryResponse[domain.Page[domain.Message]](t, libraryRequest(t, api, http.MethodGet, historyPath, "", "", nil), http.StatusOK)
			if len(history.Items) != 1 || history.Items[0].ID != confirmed.Message.ID || history.Items[0].Content != tc.content {
				t.Errorf("reopened chat did not preserve the raw constraint message: %+v", history.Items)
			}
			start := func(id string, objective domain.Message, spec fixtureRouteSpec, allowed *domain.WorkspaceGrant) domain.TaskDetails {
				t.Helper()
				result := post(id, domain.MessageInput{Content: "按刚才讨论的开始做", ThreadID: objective.ThreadID, ReplyToMessageID: objective.ID}, spec)
				work, _ := approveDirectoryFixtureStart(t, api, result, allowed, "authorize-"+id)
				return work
			}
			work := start("start-constrained-work", objective.Message, fixtureRouteSpec{Intent: routeproposal.BeginWork, Limit: routeproposal.ReadOnly}, nil)
			t.Logf("reopened thread constraint=%t, start workspace_write=%t, mandate grants=%d", durable, work.WorkspaceWrite, len(work.Mandate.GrantIDs))
			if work.WorkspaceWrite || len(work.Mandate.GrantIDs) != 0 || !strings.Contains(work.Mandate.Description, goal) ||
				!strings.Contains(work.Mandate.Description, tc.content) {
				t.Errorf("constrained start workspace_write=%t, grants=%v, description=%q", work.WorkspaceWrite, work.Mandate.GrantIDs, work.Mandate.Description)
			}
			if tc.name == "supplemental" {
				other := f.fixtureTopic(t, "独立配置变更", "other thread")
				if other.ThreadID == "" || other.ThreadID == scope.ThreadID {
					t.Fatalf("independent topic did not get its own thread: %+v", other)
				}
				otherGoal := post("other-goal", domain.MessageInput{Content: goal, ThreadID: other.ThreadID}, writeGoal)
				if otherGoal.Task != nil {
					t.Fatalf("other-thread objective started before explicit confirmation: %+v", otherGoal)
				}
				otherWork := start("start-independent-work", otherGoal.Message, fixtureRouteSpec{Intent: routeproposal.BeginWork}, &grant)
				if !otherWork.WorkspaceWrite || !slices.Equal(otherWork.Mandate.GrantIDs, []domain.ID{grant.ID}) || strings.Contains(otherWork.Mandate.Description, tc.content) {
					t.Errorf("independent thread did not retain its write authorization: %+v", otherWork.Mandate)
				}
			}
		})
	}
}

func promoteOrdinaryChatConstraint(t *testing.T, f fixture, api *http.Server, scope domain.Scope, initial domain.TaskDetails, constraint string) domain.Message {
	t.Helper()
	result := libraryResponse[domain.MessageResult](t, libraryRequest(t, routeFixtureAPI(api, fixtureRouteSpec{Intent: routeproposal.AddConstraint, Limit: routeproposal.ReadOnly}),
		http.MethodPost, channelAPI(scope)+"/messages", "ordinary-no-write-constraint", "", domain.MessageInput{ThreadID: scope.ThreadID, Content: constraint, Routing: domain.RouteDefault}), http.StatusCreated)
	if result.Task != nil || result.Decision != nil || result.Message.Scope != scope || result.Message.Content != constraint {
		t.Fatalf("constraint was routed outside the existing task's discussion: %+v", result)
	}
	work, taskErr := f.s.Task(f.ctx, scope, initial.ID)
	inputs, inputErr := f.s.WorkInputs(f.ctx, scope, initial.ID, domain.PageQuery{})
	facts, factErr := f.s.ThreadState(f.ctx, scope)
	if err := errors.Join(taskErr, inputErr, factErr); err != nil {
		t.Fatal(err)
	}
	if work.Revision != initial.Revision+1 || work.Status != domain.TaskOpen || !work.WorkspaceWrite || work.Mandate == nil || work.Assignment == nil ||
		work.Mandate.ID != initial.Mandate.ID || work.Assignment.ID != initial.Assignment.ID || len(inputs.Items) != 1 {
		t.Fatalf("constraint did not revise the existing task while preserving its historical authority: %+v, inputs=%d", work, len(inputs.Items))
	}
	input := inputs.Items[0]
	if input.TaskID != initial.ID || input.TaskRevision != work.Revision || input.AssignmentID != initial.Assignment.ID || input.MandateID != initial.Mandate.ID ||
		input.SourceMessageID != result.Message.ID || input.Content != constraint || input.Constraint != constraint || input.Scope != scope || input.Status != "pending" {
		t.Fatalf("ordinary constraint did not arrive as a pending work input on the exact task version: %+v", input)
	}
	if !slices.ContainsFunc(facts, func(fact domain.ThreadFact) bool {
		return fact.Scope == scope && fact.TaskID == initial.ID && fact.TaskRevision == work.Revision && fact.Kind == domain.ThreadConstraint &&
			fact.SourceMessageID == result.Message.ID && fact.SourceSequence == result.Message.Sequence && fact.Content == constraint
	}) {
		t.Fatalf("current task version is missing its confirmed constraint: %+v", facts)
	}
	return result.Message
}

func TestOrdinaryChatConstraintFencesWorkspaceWriteClaims(t *testing.T) {
	for _, tc := range ordinaryChatNoWriteConstraints {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			api := libraryAPI(t, f)
			scope, task, _ := ordinaryChatWriteTask(t, f, api)
			message := promoteOrdinaryChatConstraint(t, f, api, scope, task, tc.content)
			var queued []domain.Wakeup
			if err := f.db.View(f.ctx, func(r domain.Reader) error {
				var err error
				queued, err = r.WakeupQueue(10, domain.Wakeup{})
				return err
			}); err != nil || len(queued) != 2 || queued[0].Reason == queued[1].Reason {
				t.Fatalf("missing original or revised wakeup: %+v, %v", queued, err)
			}
			for _, wake := range queued {
				if wake.TaskID != task.ID || wake.Scope != scope || (wake.Reason != "authorized_work" && wake.Reason != "task_input") {
					t.Fatalf("unexpected task wakeup: %+v", wake)
				}
			}
			reopenFixture(t, &f)
			api = libraryAPI(t, f)
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			wakes := make([]domain.WakeupState, len(queued))
			waitFor(t, func() bool {
				return f.db.View(f.ctx, func(r domain.Reader) error {
					for i, initial := range queued {
						wake, err := r.Wakeup(initial.ID)
						if err != nil {
							return err
						}
						if wake.State != domain.WakeupSuppressed && wake.State != domain.WakeupSettled {
							return domain.Unavailable
						}
						wakes[i] = wake.State
					}
					return nil
				}) == nil
			})
			runs, runErr := f.s.AgentRuns(f.ctx, scope, task.AssigneeMemberID, domain.PageQuery{})
			attempts, attemptErr := f.s.Attempts(f.ctx, scope, task.ID, domain.PageQuery{})
			if err := errors.Join(runErr, attemptErr); err != nil || wakes[0] != domain.WakeupSuppressed || wakes[1] != domain.WakeupSuppressed ||
				len(runs.Items) != 0 || len(attempts.Items) != 0 {
				t.Errorf("ordinary constraint %s left wakeups %v, %d runs and %d attempts: %v", message.ID, wakes, len(runs.Items), len(attempts.Items), err)
			}
			attemptsPath := channelAPI(scope) + "/tasks/" + string(task.ID) + "/attempts"
			start := libraryRequest(t, api, http.MethodPost, attemptsPath, "manual-start-after-task-constraint", "", domain.AttemptInput{})
			if start.Code != http.StatusPreconditionFailed {
				t.Errorf("manual start under the current no-write constraint returned HTTP %d, want 412: %s", start.Code, start.Body.String())
			}
			if t.Failed() {
				return
			}
			plan := f.routedMessage(t, domain.MessageInput{ThreadID: scope.ThreadID, Content: "请整理配置变更方案，只引用群消息。",
				Routing: domain.RouteDefault}, key("text plan under no-write constraint"), fixtureRouteSpec{Intent: routeproposal.RequestWork})
			if plan.Task == nil || plan.Task.WorkspaceWrite || plan.Decision != nil {
				t.Fatalf("permitted text plan did not enter the queue without write authority: %+v", plan)
			}
			waitFor(t, func() bool {
				var err error
				runs, err = f.s.AgentRuns(f.ctx, scope, task.AssigneeMemberID, domain.PageQuery{})
				return err == nil && len(runs.Items) == 1 && runs.Items[0].State == domain.RunSucceeded
			})
			if planRun := runs.Items[0]; planRun.Attempt == nil || planRun.Attempt.TaskID != plan.Task.ID || len(planRun.Operations) != 0 {
				t.Fatalf("the next authorized action did not remain a text plan: %+v", planRun)
			}
			const replacement = "约束：允许修改文件，只限原来授权的配置目录。"
			allowed, err := f.s.AddWorkInput(f.ctx, scope, task.ID, domain.WorkInput{Content: replacement, Constraint: replacement, ConstraintMode: domain.ReplaceWorkConstraint,
				DirectoryLimit: domain.WorkDirectoryUnchanged}, key("explicit replacement of no-write constraint"))
			if err != nil {
				t.Fatal(err)
			}
			waitFor(t, func() bool {
				runs, err = f.s.AgentRuns(f.ctx, scope, task.AssigneeMemberID, domain.PageQuery{})
				return err == nil && len(runs.Items) == 2 && runs.Items[0].State == domain.RunSucceeded
			})
			run := runs.Items[0]
			if run.Attempt == nil || run.Attempt.TaskID != task.ID || run.Attempt.TaskRevision != task.Revision+2 || run.Trigger == nil || run.Trigger.ID != allowed.SourceMessageID {
				t.Fatalf("the next explicitly permitted revision did not run under the original task: %+v", run)
			}
		})
	}
}

func TestWorkspaceWriteRevisionRequiresConstraintInExecutionScope(t *testing.T) {
	f := newFixture(t)
	scope, task, _ := ordinaryChatWriteTask(t, f, libraryAPI(t, f))
	other := f.publicTopicMessage(t, "新话题：配置变更讨论", "配置变更讨论", "linked topic").Message.Scope
	input, err := f.s.AddWorkInput(f.ctx, f.scope, task.ID, domain.WorkInput{ThreadID: other.ThreadID, Content: noWorkspaceWrites, Constraint: noWorkspaceWrites,
		DirectoryLimit: domain.WorkReadOnly},
		key("constraint from linked topic"))
	if err != nil || input.Scope != other || input.TaskRevision != task.Revision+1 {
		t.Fatalf("linked topic did not create a new task version: %+v, %v", input, err)
	}
	if _, err := f.s.StartAttempt(f.ctx, scope, task.ID, domain.AttemptInput{}, key("start revised task from old scope")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("write attempt accepted a revision with no confirmed constraint in its execution scope: %v", err)
	}
}

func TestOrdinaryChatConstraintFencesActiveMemberWorkspaceWrite(t *testing.T) {
	for _, tc := range ordinaryChatNoWriteConstraints {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			api := libraryAPI(t, f)
			scope, task, grant := ordinaryChatWriteTask(t, f, api)
			finish := make(chan struct{})
			f.p.run = func(ctx context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
				at := time.Now().UTC()
				if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
					return domain.ExecutionReceipt{}, err
				}
				select {
				case <-finish:
				case <-ctx.Done():
				}
				end := time.Now().UTC()
				return domain.ExecutionReceipt{State: domain.RunAborted, Process: process, AcceptedAt: &at, FinishedAt: &end}, nil
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			request := nextRun(t, f.p)
			var identity domain.ExecutionIdentity
			waitFor(t, func() bool {
				var err error
				identity, err = f.s.AuthenticateMember(f.ctx, request.MCPToken)
				return err == nil && identity.TaskID == task.ID
			})
			publication := func(path string) domain.ToolPublishInput {
				content := "测试配置"
				return domain.ToolPublishInput{ToolWrite: domain.ToolWrite{IdempotencyKey: path},
					PublishInput: domain.PublishInput{Name: path, Content: &content, WriteGrantID: grant.ID, WritePath: path}}
			}
			first, err := policyMCP[domain.ArtifactVersion](t, api, request.MCPToken, domain.ToolPublishArtifact, publication("before.txt"))
			if err != nil || first.SourceOperationID == "" {
				t.Fatalf("the initial authorized write did not produce a receipt: %+v, %v", first, err)
			}
			promoteOrdinaryChatConstraint(t, f, api, scope, task, tc.content)
			denied := publication("after.txt")
			if _, err := policyMCP[domain.ArtifactVersion](t, api, request.MCPToken, domain.ToolPublishArtifact, denied); !errors.Is(err, domain.PreconditionFailed) {
				t.Errorf("active member MCP could still write after the current constraint: %v", err)
			}
			var problem domain.Problem
			if _, err := f.s.CallMemberTool(f.ctx, identity, domain.MemberCall{Name: domain.ToolPublishArtifact, Input: denied,
				PayloadSHA256: key("after.txt").PayloadSHA256}); !errors.As(err, &problem) || problem.Code != domain.PreconditionFailed ||
				problem.Message != "当前任务约束不允许修改工作区" {
				t.Errorf("active member write did not hit the current task's policy boundary: %v", err)
			}
			if _, err := os.Stat(filepath.Join(grant.Root, "after.txt")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("denied write left a filesystem effect: %v", err)
			}
			claims := func() []domain.ResourceClaim {
				var items []domain.ResourceClaim
				if err := f.db.View(f.ctx, func(r domain.Reader) error {
					var err error
					items, err = r.Claims(identity.TurnID)
					return err
				}); err != nil {
					t.Fatal(err)
				}
				return items
			}
			run, err := f.s.AgentRun(f.ctx, identity.TurnID)
			if err != nil || run.State != domain.RunRunning || run.Attempt == nil || run.Attempt.TaskRevision != task.Revision || len(claims()) != 1 {
				t.Fatalf("constraint prematurely changed the original execution or claim: %+v, %v", run, err)
			}
			cancelled, err := f.s.CancelAttempt(f.ctx, scope.ProjectID, identity.AttemptID, key("cancel old write attempt"))
			if err != nil || cancelled.State != domain.RunCancelRequested || len(claims()) != 1 {
				t.Fatalf("cancellation released the active claim before a terminal receipt: %+v, %v", cancelled, err)
			}
			close(finish)
			waitFor(t, func() bool {
				var err error
				run, err = f.s.AgentRun(f.ctx, identity.TurnID)
				return err == nil && run.State == domain.RunAborted && run.Receipt != nil
			})
			if len(claims()) != 0 || len(run.Operations) != 1 || run.Operations[0].ID != first.SourceOperationID || run.Operations[0].Outcome != domain.OperationDone {
				t.Fatalf("terminal receipt did not release the claim and retain the authorized write: %+v", run.Operations)
			}
		})
	}
}
