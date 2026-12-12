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

func TestMemberMutationReplaysAfterTaskDirectoryConstraint(t *testing.T) {
	t.Setenv("HOME", "")
	const limit = "约束：只提交方案"
	args := domain.ToolExplanationInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "explanation"}, Text: "已核对默认配置"}
	router := scriptedFixtureRoutes(map[string]fixtureRouteSpec{limit: {Intent: routeproposal.AddConstraint, Limit: routeproposal.NoAccess}})
	f, owner, active, finish := prepareMemberReplayFixture(t, t.TempDir(), domain.ToolPublishRunExplanation, args, router)
	f.startLegacyChannel(t)
	grant := writeGrant(t, f, owner.ID, "configuration directory")
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true,
		AllowPreparation: true, AllowAutoText: true, AllowWorkspaceChanges: true}, key("write policy")); err != nil {
		t.Fatal(err)
	}
	api, channel := libraryAPI(t, f), channelAPI(f.scope)
	scope := f.scope
	work := authorizeReplayWriteTask(t, f, scope, owner, grant, "请修改文件恢复默认值")
	if work.Task == nil || !work.Task.WorkspaceWrite {
		t.Fatalf("chat did not admit the fixture write task after authorization: %+v", work)
	}
	taskPath := channel + "/tasks/" + string(work.Task.ID)
	initial := libraryResponse[domain.TaskDetails](t, libraryRequest(t, api, http.MethodGet, taskPath, "", "", nil), http.StatusOK)
	if initial.Mandate == nil || !slices.Equal(initial.Mandate.GrantIDs, []domain.ID{grant.ID}) {
		t.Fatalf("initial task lacks its write grant: %+v", initial)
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
	unlinked := libraryResponse[domain.MessageResult](t, request(http.MethodPost, channel+"/messages", "unlinked-discussion",
		domain.MessageInput{Content: "只讨论：" + limit}), http.StatusCreated)
	if unlinked.Message.Scope != scope || unlinked.Message.TaskID != "" {
		t.Fatalf("channel discussion gained a task association: %+v", unlinked.Message)
	}
	input := libraryResponse[domain.TaskWorkInput](t, request(http.MethodPost, taskPath+"/work-inputs", "active-task-constraint",
		domain.WorkInput{Content: limit, Constraint: limit, DirectoryLimit: domain.WorkNoDirectory}), http.StatusCreated)
	inputs := libraryResponse[domain.Page[domain.TaskWorkInput]](t, request(http.MethodGet, taskPath+"/work-inputs", "", nil), http.StatusOK)
	if !slices.ContainsFunc(inputs.Items, func(saved domain.TaskWorkInput) bool {
		return saved.ID == input.ID && saved.Scope == scope && saved.TaskID == initial.ID &&
			saved.SourceMessageID == input.SourceMessageID && saved.Constraint == limit && saved.AfterRevision != 0
	}) {
		t.Fatalf("effective task state is missing %q: %+v", limit, inputs.Items)
	}
	task := libraryResponse[domain.TaskDetails](t, request(http.MethodGet, taskPath, "", nil), http.StatusOK)
	if task.Revision != initial.Revision+1 || task.Mandate == nil || task.Mandate.AuthorityGeneration <= initial.Mandate.AuthorityGeneration {
		t.Fatalf("task constraint did not revise the old authorization: %+v", task)
	}

	call := func(in domain.ToolExplanationInput) *httptest.ResponseRecorder {
		t.Helper()
		return memberReplayFixtureMCP(t, binding, domain.ToolPublishRunExplanation, in)
	}
	if got := call(args); got.Code != binding.Status || got.Body.String() != binding.Receipt {
		t.Errorf("same-key replay after the task constraint = HTTP %d %s, want the original response", got.Code, got.Body)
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
	denied("new key after the effective task constraint", newKey, domain.PreconditionFailed)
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
	work := f.routedMessage(t, domain.MessageInput{Content: content}, key("start"),
		fixtureRouteSpec{Intent: routeproposal.RequestWork, Goal: content, Need: routeproposal.WorkspaceWrite, SpeakerNames: []string{owner.Name},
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
