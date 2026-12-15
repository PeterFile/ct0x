package platform_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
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
		channel+"/tasks", "", "", nil), http.StatusOK)
	if len(tasks.Items) != 1 {
		t.Fatalf("approval produced %d tasks in its channel, want 1", len(tasks.Items))
	}
	work := libraryResponse[domain.TaskDetails](t, libraryRequest(t, api, http.MethodGet, channel+"/tasks/"+string(tasks.Items[0].ID), "", "", nil), http.StatusOK)
	if work.Mandate == nil || work.Mandate.OriginMessageID != answered.AnswerMessageID || work.Mandate.AuthorityKind != domain.ExplicitAuthority ||
		(domain.Scope{ProjectID: work.ProjectID, ChannelID: work.ChannelID}) != scope {
		t.Fatalf("task did not bind the explicit approval and channel: %+v", work)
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
	request := libraryResponse[domain.MessageResult](t, libraryRequest(t, routeFixtureAPI(f, api, fixtureDirectoryRoute(routeproposal.RequestWork, routeproposal.WorkspaceWrite, grant)),
		http.MethodPost, channelAPI(f.scope)+"/messages", "ordinary-write-request", "",
		domain.MessageInput{Content: "请修改文件配置。"}), http.StatusCreated)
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

func TestUnlinkedDiscussionDoesNotChangeTaskConstraints(t *testing.T) {
	f := newFixture(t)
	api := libraryAPI(t, f)
	scope, task, _ := ordinaryChatWriteTask(t, f, api)
	const wording = "补充约束：禁止修改任何文件"
	discussion := f.routedMessage(t, domain.MessageInput{Content: wording}, key("discuss constraint"), fixtureRouteSpec{})
	original, err := f.s.Task(f.ctx, scope, task.ID)
	if err != nil || original.Revision != task.Revision || original.Mandate == nil || original.Mandate.ID != task.Mandate.ID || discussion.Message.TaskID != "" {
		t.Fatalf("channel discussion changed a task without a task reference: %+v, %v", original, err)
	}
	path := channelAPI(scope) + "/tasks/" + string(task.ID) + "/attempts"
	libraryResponse[domain.Attempt](t, libraryRequest(t, api, http.MethodPost, path, "unlinked-discussion", "", domain.AttemptInput{}), http.StatusCreated)
	result := f.routedMessage(t, domain.MessageInput{Content: wording, TaskID: task.ID}, key("supplement exact task"), fixtureRouteSpec{})
	reopenFixture(t, &f)
	inputs, err := f.s.WorkInputs(f.ctx, scope, task.ID, domain.PageQuery{})
	if err != nil || len(inputs.Items) != 1 || inputs.Items[0].SourceMessageID != result.Message.ID ||
		inputs.Items[0].Constraint != wording || inputs.Items[0].TaskRevision != task.Revision+1 {
		t.Fatalf("linked requirement was not retained at the new task revision: %+v, %v", inputs.Items, err)
	}
}

func promoteOrdinaryChatConstraint(t *testing.T, f fixture, api *http.Server, scope domain.Scope, initial domain.TaskDetails, constraint string) domain.Message {
	t.Helper()
	result := readSettledInvestigationChat(t, f, api, scope, "ordinary-no-write-constraint",
		domain.MessageInput{Content: constraint, TaskID: initial.ID})
	if result.Task != nil || result.Decision != nil || result.Message.Scope != scope || result.Message.Content != constraint {
		t.Fatalf("constraint was routed outside the owning task and channel: %+v", result)
	}
	work, taskErr := f.s.Task(f.ctx, scope, initial.ID)
	inputs, inputErr := f.s.WorkInputs(f.ctx, scope, initial.ID, domain.PageQuery{})
	facts := taskContextFacts(t, f, scope, initial.ID)
	if err := errors.Join(taskErr, inputErr); err != nil {
		t.Fatal(err)
	}
	if work.Revision != initial.Revision+1 || (work.Status != domain.TaskQueued && work.Status != domain.TaskRunning) || !work.WorkspaceWrite || work.Mandate == nil || work.Assignment == nil ||
		work.Mandate.AuthorityGeneration <= initial.Mandate.AuthorityGeneration || work.Assignment.MemberID != initial.Assignment.MemberID || len(inputs.Items) != 1 {
		t.Fatalf("constraint did not revise the existing task while preserving its historical authority: %+v, inputs=%d", work, len(inputs.Items))
	}
	input := inputs.Items[0]
	if input.TaskID != initial.ID || input.TaskRevision != work.Revision || input.AssignmentID != work.Assignment.ID || input.MandateID != work.Mandate.ID ||
		input.SourceMessageID != result.Message.ID || input.Content != constraint || input.Constraint != constraint || input.Scope != scope || input.Status != "pending" {
		t.Fatalf("ordinary constraint did not arrive as a pending work input on the exact task version: %+v", input)
	}
	if !slices.ContainsFunc(facts, func(fact domain.ContextFact) bool {
		return fact.Scope == scope && fact.TaskID == initial.ID && fact.TaskRevision == work.Revision && fact.Kind == domain.FactConstraint &&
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
			plan := f.routedMessage(t, domain.MessageInput{Content: "请整理配置变更方案，只引用群消息。"}, key("text plan under no-write constraint"), fixtureRouteSpec{Intent: routeproposal.RequestWork})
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

func TestWorkspaceWriteRevisionRequiresTaskChannel(t *testing.T) {
	f := newFixture(t)
	scope, task, _ := ordinaryChatWriteTask(t, f, libraryAPI(t, f))
	other := sliceChannel(t, f, false)
	_, err := f.s.AddWorkInput(f.ctx, other.scope, task.ID, domain.WorkInput{Content: noWorkspaceWrites,
		Constraint: noWorkspaceWrites, DirectoryLimit: domain.WorkReadOnly}, key("foreign task constraint"))
	if !errors.Is(err, domain.NotFound) && !errors.Is(err, domain.Forbidden) {
		t.Fatalf("foreign channel revised a write task: %v", err)
	}
	unchanged, err := f.s.Task(f.ctx, scope, task.ID)
	if err != nil || unchanged.Revision != task.Revision || unchanged.Mandate.ID != task.Mandate.ID {
		t.Fatalf("rejected input changed the task or authorization: %+v, %v", unchanged, err)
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
			write := func(path string) domain.ToolWriteWorkspaceFileInput {
				content := "测试配置"
				return domain.ToolWriteWorkspaceFileInput{ToolWrite: domain.ToolWrite{IdempotencyKey: path},
					Content: content, WriteGrantID: grant.ID, Path: path}
			}
			first, err := policyMCP[domain.ToolWriteWorkspaceFileResult](t, api, request.MCPToken, domain.ToolWriteWorkspaceFile, write("before.txt"))
			if err != nil || first.OperationID == "" {
				t.Fatalf("the initial authorized write did not produce a receipt: %+v, %v", first, err)
			}
			before, err := os.ReadFile(filepath.Join(grant.Root, "before.txt"))
			if err != nil || string(before) != "测试配置" {
				t.Fatalf("the authorized configuration did not reach disk: %q, %v", before, err)
			}
			promoteOrdinaryChatConstraint(t, f, api, scope, task, tc.content)
			denied := write("after.txt")
			if _, err := policyMCP[domain.ToolWriteWorkspaceFileResult](t, api, request.MCPToken, domain.ToolWriteWorkspaceFile, denied); !errors.Is(err, domain.PreconditionFailed) {
				t.Errorf("active member MCP could still write after the current constraint: %v", err)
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
			if len(claims()) != 0 || len(run.Operations) != 1 || run.Operations[0].ID != first.OperationID || run.Operations[0].Outcome != domain.OperationDone {
				t.Fatalf("terminal receipt did not release the claim and retain the authorized write: %+v", run.Operations)
			}
		})
	}
}
