package platform_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestPublishArtifactReplaysCommittedReceiptAfterAuthorityChanges(t *testing.T) {
	t.Setenv("HOME", "")
	body := "第一版方案正文"
	args := domain.ToolPublishInput{
		ToolWrite:    domain.ToolWrite{IdempotencyKey: "publish-artifact-only"},
		PublishInput: domain.PublishInput{Name: "plan.md", Content: &body},
	}
	f, owner, active, finish := prepareMemberReplayFixture(t, t.TempDir(), domain.ToolPublishArtifact, args)
	f.startLegacyChannel(t)
	grant := writeGrant(t, f, owner.ID, "artifact replay directory")
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true,
		AllowPreparation: true, AllowAutoText: true, AllowWorkspaceChanges: true}, key("write policy")); err != nil {
		t.Fatal(err)
	}
	api, channel := libraryAPI(t, f), channelAPI(f.scope)
	setupChat := func(id string, in domain.MessageInput) domain.MessageResult {
		t.Helper()
		return libraryResponse[domain.MessageResult](t, libraryRequest(t, api, http.MethodPost, channel+"/messages", id, "", in), http.StatusCreated)
	}
	scope := setupChat("goal", domain.MessageInput{Content: "目标：修改文件恢复默认值",
		RecipientMemberIDs: []domain.ID{"unavailable-member"}}).Message.Scope
	work := authorizeReplayWriteTask(t, f, scope, owner, grant, "请按目标修改文件")
	if work.Task == nil || !work.Task.WorkspaceWrite {
		t.Fatalf("chat did not admit write task: %+v", work)
	}
	taskPath := channel + "/tasks/" + string(work.Task.ID)
	initial := libraryResponse[domain.TaskDetails](t, libraryRequest(t, api, http.MethodGet, taskPath, "", "", nil), http.StatusOK)
	if initial.Mandate == nil || !slices.Equal(initial.Mandate.GrantIDs, []domain.ID{grant.ID}) {
		t.Fatalf("initial task missing write grant: %+v", initial)
	}

	binding := awaitMemberReplayFixture(t, f, owner.ID, active)
	var first libraryRPCResult
	if err := json.Unmarshal([]byte(binding.Receipt), &first); err != nil {
		t.Fatal(err)
	}
	version := libraryToolPayload[domain.ArtifactVersion](t, first, false)
	if version.ArtifactID == "" || version.ID == "" || version.SourceTaskID != work.Task.ID || !version.Applied {
		t.Fatalf("initial publish_artifact did not commit: %+v", version)
	}

	base := strings.TrimSuffix(binding.Endpoint, domain.MemberMCPPath)
	request := func(method, path, id string, in any) *httptest.ResponseRecorder {
		t.Helper()
		return memberReplayFixtureHTTP(t, method, base+path, id, "", in)
	}
	call := func(in domain.ToolPublishInput) *httptest.ResponseRecorder {
		t.Helper()
		return memberReplayFixtureMCP(t, binding, domain.ToolPublishArtifact, in)
	}
	libraryResponse[domain.MessageResult](t, request(http.MethodPost, channel+"/messages", "deny-write",
		domain.MessageInput{Content: "约束：只提交方案"}), http.StatusCreated)
	libraryResponse[domain.TaskWorkInput](t, request(http.MethodPost, taskPath+"/work-inputs", "bump-revision",
		domain.WorkInput{Constraint: "仅输出核对说明", Content: "仅输出核对说明", DirectoryLimit: domain.WorkNoDirectory}), http.StatusCreated)

	if got := call(args); got.Code != binding.Status || got.Body.String() != binding.Receipt {
		t.Errorf("same-key replay after constraint and revision bump = HTTP %d %s, want %s", got.Code, got.Body, binding.Receipt)
	}
	expectCode := func(label string, in domain.ToolPublishInput, want domain.Code) {
		t.Helper()
		problem := libraryToolPayload[domain.Problem](t, libraryResponse[libraryRPCResult](t, call(in), http.StatusOK), true)
		if problem.Code != want {
			t.Errorf("%s = %s, want %s", label, problem.Code, want)
		}
	}
	alt := "修改后的不同正文"
	changed := args
	changed.Content = &alt
	expectCode("same key with changed content", changed, domain.Conflict)
	invalidSameKey := args
	invalidSameKey.ArtifactID = "unknown"
	expectCode("same key with invalid payload", invalidSameKey, domain.Conflict)
	newKey := args
	newKey.IdempotencyKey = "publish-artifact-only-new"
	expectCode("new key after revision bump", newKey, domain.PreconditionFailed)

	memberPath := channel + "/members/" + string(owner.ID)
	disabled := owner.MemberInput
	disabled.Tools = []domain.ToolName{domain.ToolListMembers}
	libraryResponse[domain.Member](t, request(http.MethodPatch, memberPath, "disable-publish", disabled), http.StatusOK)
	expectCode("replay with tool disabled", args, domain.Forbidden)
	expectCode("invalid replay with tool disabled", invalidSameKey, domain.Forbidden)
	libraryResponse[domain.Member](t, request(http.MethodPatch, memberPath, "restore-publish", owner.MemberInput), http.StatusOK)
	libraryResponse[domain.Member](t, request(http.MethodDelete, memberPath, "leave-member", nil), http.StatusOK)
	expectCode("replay after member left", args, domain.Forbidden)

	finish()
	waitProviderRun(t, f, owner.ID, domain.RunSucceeded)
	if got := call(args); got.Code != http.StatusUnauthorized {
		t.Errorf("replay after turn ended = HTTP %d, want 401", got.Code)
	}
}
