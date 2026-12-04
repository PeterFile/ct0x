package platform_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestMemberMutationReplaysAfterThreadDirectoryConstraint(t *testing.T) {
	t.Setenv("HOME", "")
	const limit = "约束：只提交方案"
	args := domain.ToolExplanationInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "explanation"}, Text: "已核对默认配置"}
	router := scriptedFixtureRoutes(map[string]fixtureRouteSpec{limit: {Intent: routeproposal.AddConstraint, Limit: routeproposal.NoAccess}})
	f, owner, active, finish := startMemberReplayFixture(t, t.TempDir(), domain.ToolPublishRunExplanation, args, router)
	observer, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "另一位参与者", ProviderID: owner.ProviderID}, key("observer"))
	if err != nil {
		t.Fatal(err)
	}
	grant := writeGrant(t, f, owner.ID, "configuration directory")
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true,
		AllowPreparation: true, AllowAutoText: true, AllowWorkspaceChanges: true}, key("write policy")); err != nil {
		t.Fatal(err)
	}
	api, channel := libraryAPI(t, f), channelAPI(f.scope)
	setupChat := func(id string, in domain.MessageInput) domain.MessageResult {
		t.Helper()
		return libraryResponse[domain.MessageResult](t, libraryRequest(t, api, http.MethodPost, channel+"/messages", id, "", in), http.StatusCreated)
	}
	scope := setupChat("goal", domain.MessageInput{Content: "目标：修改文件恢复默认值", Routing: domain.RoutePublic}).Message.Scope
	previous := f.routedMessage(t, domain.MessageInput{ThreadID: scope.ThreadID, Content: "约束：结果使用中文"}, key("existing-constraint"),
		fixtureRouteSpec{Intent: routeproposal.AddConstraint}).Message
	work := authorizeReplayWriteTask(t, f, scope, owner, grant, "请修改文件恢复默认值")
	if scope.ThreadID == "" || work.Task == nil || !work.Task.WorkspaceWrite {
		t.Fatalf("chat did not admit the fixture write task after authorization: %+v", work)
	}
	taskPath := channel + "/tasks/" + string(work.Task.ID)
	initial := libraryResponse[domain.TaskDetails](t, libraryRequest(t, api, http.MethodGet, taskPath, "", "", nil), http.StatusOK)
	if initial.Mandate == nil || !slices.Equal(initial.Mandate.GrantIDs, []domain.ID{grant.ID}) || !strings.Contains(initial.Description, previous.Content) {
		t.Fatalf("initial task lacks its write grant or previous constraint: %+v", initial)
	}

	binding := awaitMemberReplayFixture(t, f, owner.ID, active)
	var first libraryRPCResult
	if err := json.Unmarshal([]byte(binding.Receipt), &first); err != nil {
		t.Fatal(err)
	}
	receipt := libraryToolPayload[domain.RunExplanation](t, first, false)
	if receipt.TurnID == "" || receipt.Text != args.Text || receipt.CreatedAt.IsZero() {
		t.Fatalf("offline MCP did not publish the run explanation: %+v", receipt)
	}
	t.Log("offline ACP fixture published the run explanation before the chat constraint")

	base := strings.TrimSuffix(binding.Endpoint, domain.MemberMCPPath)
	request := func(method, path, id string, in any) *httptest.ResponseRecorder {
		t.Helper()
		return memberReplayFixtureHTTP(t, method, base+path, id, "", in)
	}
	factsPath := channel + "/threads/" + string(scope.ThreadID) + "/state"
	public := libraryResponse[domain.MessageResult](t, request(http.MethodPost, channel+"/messages", "public-constraint-text",
		domain.MessageInput{ThreadID: scope.ThreadID, Content: limit, Routing: domain.RoutePublic}), http.StatusCreated)
	if public.Message.Scope != scope || public.Message.Content != limit || public.Task != nil || public.Decision != nil || len(public.Deliveries) != 0 {
		t.Fatalf("public chat did not preserve the original thread and raw text: %+v", public)
	}
	if textFacts := libraryResponse[[]domain.ThreadFact](t, request(http.MethodGet, factsPath, "", nil), http.StatusOK); slices.ContainsFunc(textFacts, func(fact domain.ThreadFact) bool { return fact.SourceMessageID == public.Message.ID }) {
		t.Fatal("public text became an effective thread constraint without typed routing")
	}
	constraint := libraryResponse[domain.MessageResult](t, request(http.MethodPost, channel+"/messages", "active-thread-constraint",
		domain.MessageInput{ThreadID: scope.ThreadID, Content: limit, RecipientMemberIDs: []domain.ID{observer.ID}}), http.StatusCreated)
	if constraint.Message.Scope != scope || constraint.Message.Route == nil || constraint.Message.Route.Status != domain.MessageRouteResolved ||
		constraint.Task != nil || constraint.Decision != nil || len(constraint.Deliveries) != 0 {
		t.Fatalf("ordinary typed constraint did not settle in the original thread: %+v", constraint)
	}
	facts := libraryResponse[[]domain.ThreadFact](t, request(http.MethodGet, factsPath, "", nil), http.StatusOK)
	if !slices.ContainsFunc(facts, func(fact domain.ThreadFact) bool {
		return fact.Scope == scope && fact.Kind == domain.ThreadConstraint && fact.SourceMessageID == constraint.Message.ID && fact.Content == limit
	}) {
		t.Fatalf("effective thread state is missing %q: %+v", limit, facts)
	}
	task := libraryResponse[domain.TaskDetails](t, request(http.MethodGet, taskPath, "", nil), http.StatusOK)
	if task.Revision != initial.Revision || task.Mandate == nil || task.Mandate.ID != initial.Mandate.ID || !strings.Contains(task.Description, previous.Content) {
		t.Fatalf("thread constraint changed the original task revision or discarded its previous constraint: %+v", task)
	}
	t.Log("HTTP chat committed the thread constraint and kept the original task revision and requirements")

	call := func(in domain.ToolExplanationInput) *httptest.ResponseRecorder {
		t.Helper()
		return memberReplayFixtureMCP(t, binding, domain.ToolPublishRunExplanation, in)
	}
	if got := call(args); got.Code != binding.Status || got.Body.String() != binding.Receipt {
		t.Errorf("same-key replay after the public constraint = HTTP %d %s, want the original response", got.Code, got.Body)
	} else {
		t.Log("same-key replay returned the original response byte for byte")
	}
	denied := func(label string, in domain.ToolExplanationInput, want domain.Code) {
		t.Helper()
		problem := libraryToolPayload[domain.Problem](t, libraryResponse[libraryRPCResult](t, call(in), http.StatusOK), true)
		if problem.Code != want {
			t.Errorf("%s returned %s, want %s", label, problem.Code, want)
		} else {
			t.Logf("%s returned %s", label, problem.Code)
		}
	}
	newKey := args
	newKey.IdempotencyKey = "new-explanation"
	denied("new key after the effective thread constraint", newKey, domain.PreconditionFailed)
	changed := args
	changed.Text = "另一份说明"
	denied("same key with changed payload", changed, domain.Conflict)

	run := libraryResponse[domain.AgentRun](t, request(http.MethodGet, "/api/v1/me/agent-runs/"+string(receipt.TurnID), "", nil), http.StatusOK)
	if (run.State != domain.RunStarting && run.State != domain.RunRunning) || run.MemberID != owner.ID || run.Scope != scope ||
		run.Attempt == nil || run.Attempt.TaskID != task.ID || run.PublicExplanation != receipt.Text ||
		run.PublicExplanationAt == nil || !run.PublicExplanationAt.Equal(receipt.CreatedAt) {
		t.Fatalf("active run lost the original persisted explanation: %+v", run)
	}
	t.Log("run detail still contains the original explanation and timestamp")
	memberPath := channel + "/members/" + string(owner.ID)
	disabled := owner.MemberInput
	disabled.Tools = []domain.ToolName{domain.ToolListMembers}
	libraryResponse[domain.Member](t, request(http.MethodPatch, memberPath, "disable-explanation", disabled), http.StatusOK)
	denied("replay with the tool disabled", args, domain.Forbidden)
	libraryResponse[domain.Member](t, request(http.MethodPatch, memberPath, "restore-explanation", owner.MemberInput), http.StatusOK)
	libraryResponse[domain.Member](t, request(http.MethodDelete, memberPath, "leave", nil), http.StatusOK)
	denied("replay after the member left", args, domain.Forbidden)

	finish()
	waitProviderRun(t, f, owner.ID, domain.RunSucceeded)
	if got := call(args); got.Code != http.StatusUnauthorized {
		t.Errorf("replay after the turn ended = HTTP %d %s, want HTTP 401", got.Code, got.Body)
	}
}

func authorizeReplayWriteTask(t *testing.T, f fixture, scope domain.Scope, owner domain.Member, grant domain.WorkspaceGrant, content string) domain.MessageResult {
	t.Helper()
	work := f.routedMessage(t, domain.MessageInput{ThreadID: scope.ThreadID, Content: content, RecipientMemberIDs: []domain.ID{owner.ID}}, key("start"),
		fixtureRouteSpec{Intent: routeproposal.RequestWork, Goal: content, Need: routeproposal.WorkspaceWrite,
			Target: routeproposal.CandidateRoot, RootLabel: filepath.Base(grant.ResolvedRoot)})
	if work.Task != nil {
		return work
	}
	choice := grantDecisionChoice(t, work.Decision, grant)
	if _, err := f.s.AnswerDecision(f.ctx, work.Decision.ID, domain.AnswerInput{Version: work.Decision.Version, OptionIndex: &choice}, key("approve replay write")); err != nil {
		t.Fatal(err)
	}
	tasks, err := f.s.Tasks(f.ctx, scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 1 {
		t.Fatalf("expected one manually authorized fixture write task: %+v %v", tasks, err)
	}
	work.Task = &tasks.Items[0]
	return work
}
