package platform_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestPublishArtifactReplaysCommittedReceiptAfterAuthorityChanges(t *testing.T) {
	t.Run("artifact_only", func(t *testing.T) {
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
		ambiguous := args
		ambiguous.IdempotencyKey = "publish-artifact-only-ambiguous"
		ambiguous.Path = "plan.md"
		fresh := call(ambiguous)
		if result := libraryResponse[libraryRPCResult](t, fresh, http.StatusOK); result.Error.Code != -32602 ||
			!strings.Contains(fresh.Body.String(), "path 和 content 必须且只能填写其中一项") {
			t.Fatalf("ambiguous sources with a new key: %s", fresh.Body.String())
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
		invalidSameKey := domain.ToolPublishInput{
			ToolWrite:    args.ToolWrite,
			PublishInput: domain.PublishInput{Name: "plan.md"},
		}
		expectCode("same key with invalid payload", invalidSameKey, domain.Conflict)
		ambiguous.IdempotencyKey = args.IdempotencyKey
		expectCode("same key with two sources", ambiguous, domain.Conflict)
		newKey := args
		newKey.IdempotencyKey = "publish-artifact-only-new"
		expectCode("new key after revision bump", newKey, domain.PreconditionFailed)

		memberPath := channel + "/members/" + string(owner.ID)
		disabled := owner.MemberInput
		disabled.Tools = []domain.ToolName{domain.ToolListMembers}
		libraryResponse[domain.Member](t, request(http.MethodPatch, memberPath, "disable-publish", disabled), http.StatusOK)
		expectCode("replay with tool disabled", args, domain.Forbidden)
		expectCode("invalid replay with tool disabled", ambiguous, domain.Forbidden)
		libraryResponse[domain.Member](t, request(http.MethodPatch, memberPath, "restore-publish", owner.MemberInput), http.StatusOK)
		libraryResponse[domain.Member](t, request(http.MethodDelete, memberPath, "leave-member", nil), http.StatusOK)
		expectCode("replay after member left", args, domain.Forbidden)

		finish()
		waitProviderRun(t, f, owner.ID, domain.RunSucceeded)
		if got := call(args); got.Code != http.StatusUnauthorized {
			t.Errorf("replay after turn ended = HTTP %d, want 401", got.Code)
		}
	})

	t.Run("workspace_write", func(t *testing.T) {
		t.Setenv("HOME", "")
		f, owner, active, finish := prepareMemberReplayFixture(t, t.TempDir(), domain.ToolListMembers, domain.ToolPage{Limit: 5})
		f.startLegacyChannel(t)
		grant := writeGrant(t, f, owner.ID, "workspace write replay")
		if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true,
			AllowPreparation: true, AllowAutoText: true, AllowWorkspaceChanges: true}, key("write policy")); err != nil {
			t.Fatal(err)
		}
		api, channel := libraryAPI(t, f), channelAPI(f.scope)
		setupChat := func(id string, in domain.MessageInput) domain.MessageResult {
			t.Helper()
			return libraryResponse[domain.MessageResult](t, libraryRequest(t, api, http.MethodPost, channel+"/messages", id, "", in), http.StatusCreated)
		}
		scope := setupChat("goal", domain.MessageInput{Content: "目标：修改文件写入结果",
			RecipientMemberIDs: []domain.ID{"unavailable-member"}}).Message.Scope
		work := authorizeReplayWriteTask(t, f, scope, owner, grant, "请按目标修改文件")
		if work.Task == nil || !work.Task.WorkspaceWrite {
			t.Fatalf("chat did not admit write task: %+v", work)
		}

		binding := awaitMemberReplayFixture(t, f, owner.ID, active)
		base := strings.TrimSuffix(binding.Endpoint, domain.MemberMCPPath)
		request := func(method, path, id string, in any) *httptest.ResponseRecorder {
			t.Helper()
			return memberReplayFixtureHTTP(t, method, base+path, id, "", in)
		}
		call := func(in domain.ToolPublishInput) *httptest.ResponseRecorder {
			t.Helper()
			return memberReplayFixtureMCP(t, binding, domain.ToolPublishArtifact, in)
		}

		body := "已写入落盘的初始内容\n"
		args := domain.ToolPublishInput{
			ToolWrite: domain.ToolWrite{IdempotencyKey: "publish-workspace-write"},
			PublishInput: domain.PublishInput{
				Name:         "result.txt",
				Content:      &body,
				WriteGrantID: grant.ID,
				WritePath:    "result.txt",
			},
		}
		firstResp := call(args)
		firstResult := libraryResponse[libraryRPCResult](t, firstResp, http.StatusOK)
		if firstResult.Result.IsError {
			t.Fatalf("initial workspace publication failed: %s", firstResp.Body)
		}
		version := libraryToolPayload[domain.ArtifactVersion](t, firstResult, false)
		if version.ArtifactID == "" || version.ID == "" || version.SourceTaskID != work.Task.ID || !version.Applied {
			t.Fatalf("initial workspace publish_artifact did not commit: %+v", version)
		}
		writtenPath := filepath.Join(grant.ResolvedRoot, "result.txt")
		disk, err := os.ReadFile(writtenPath)
		if err != nil || string(disk) != body {
			t.Fatalf("workspace file = %q (%v), want %q", disk, err, body)
		}

		libraryResponse[domain.TaskWorkInput](t, request(http.MethodPost, channel+"/tasks/"+string(work.Task.ID)+"/work-inputs", "deny-write",
			domain.WorkInput{Content: "只提交方案", Constraint: "只提交方案", DirectoryLimit: domain.WorkNoDirectory}), http.StatusCreated)
		libraryResponse[domain.WorkspaceGrant](t, request(http.MethodDelete, channel+"/workspace-grants/"+string(grant.ID), "revoke-grant", nil), http.StatusOK)

		if got := call(args); got.Code != firstResp.Code || got.Body.String() != firstResp.Body.String() {
			t.Errorf("same-key workspace replay after constraint and grant revocation = HTTP %d %s, want %s", got.Code, got.Body, firstResp.Body)
		}
		expectCode := func(label string, in domain.ToolPublishInput, want domain.Code) {
			t.Helper()
			problem := libraryToolPayload[domain.Problem](t, libraryResponse[libraryRPCResult](t, call(in), http.StatusOK), true)
			if problem.Code != want {
				t.Errorf("%s = %s, want %s", label, problem.Code, want)
			}
		}
		alt := "篡改后的内容\n"
		changed := args
		changed.Content = &alt
		expectCode("same key with changed content", changed, domain.Conflict)
		withoutGrant := domain.ToolPublishInput{
			ToolWrite:    args.ToolWrite,
			PublishInput: domain.PublishInput{Name: "result.txt", Content: &body},
		}
		expectCode("same key without write grant", withoutGrant, domain.Conflict)
		invalidSameKey := domain.ToolPublishInput{
			ToolWrite:    args.ToolWrite,
			PublishInput: domain.PublishInput{Name: "result.txt", WriteGrantID: grant.ID},
		}
		expectCode("same key with invalid payload", invalidSameKey, domain.Conflict)

		newKey := args
		newKey.IdempotencyKey = "publish-workspace-write-new"
		newKey.WritePath = "second.txt"
		expectCode("new key after revocation and constraint", newKey, domain.PreconditionFailed)
		if _, err := os.Stat(filepath.Join(grant.ResolvedRoot, "second.txt")); !os.IsNotExist(err) {
			t.Errorf("second.txt should not exist after authority revocation, err=%v", err)
		}
		diskAfter, err := os.ReadFile(writtenPath)
		if err != nil || string(diskAfter) != body {
			t.Errorf("workspace file changed after replay = %q (%v), want %q", diskAfter, err, body)
		}

		memberPath := channel + "/members/" + string(owner.ID)
		disabled := owner.MemberInput
		disabled.Tools = []domain.ToolName{domain.ToolListMembers}
		libraryResponse[domain.Member](t, request(http.MethodPatch, memberPath, "disable-publish", disabled), http.StatusOK)
		expectCode("replay with tool disabled", args, domain.Forbidden)
		libraryResponse[domain.Member](t, request(http.MethodPatch, memberPath, "restore-publish", owner.MemberInput), http.StatusOK)
		libraryResponse[domain.Member](t, request(http.MethodDelete, memberPath, "leave-member", nil), http.StatusOK)
		expectCode("replay after member left", args, domain.Forbidden)

		finish()
		waitProviderRun(t, f, owner.ID, domain.RunSucceeded)
		if got := call(args); got.Code != http.StatusUnauthorized {
			t.Errorf("replay after turn ended = HTTP %d, want 401", got.Code)
		}
	})
}
