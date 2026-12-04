package platform_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestProjectExperienceReplayAfterAcceptance(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFixture(t)
	server := libraryAPI(t, f)
	member := domain.MemberInput{Name: "任务负责人", ProviderID: "test", Lifecycle: domain.Permanent,
		Tools: []domain.ToolName{domain.ToolRecordExperience, domain.ToolSearchExperiences, domain.ToolSubmitResult}}
	owner, err := f.s.SaveMember(f.ctx, f.scope, "", member, key("experience owner"))
	if err != nil {
		t.Fatal(err)
	}

	ready, release := make(chan struct{}, 1), make(chan struct{})
	finish := sync.OnceFunc(func() { close(release) })
	defer finish()
	f.p.run = func(ctx context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		if err := emit(domain.ProviderEvent{Process: &process}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		select {
		case ready <- struct{}{}:
		case <-ctx.Done():
		}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	nextToken := func() string {
		t.Helper()
		run := nextRun(t, f.p)
		select {
		case <-ready:
		case <-time.After(4 * time.Second):
			t.Fatal("fixture turn did not expose an active MCP identity")
		}
		return run.MCPToken
	}
	call := func(token string, name domain.ToolName, args any) *httptest.ResponseRecorder {
		return libraryRequest(t, server, http.MethodPost, domain.MemberMCPPath, "", token, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args},
		})
	}
	denied := func(label string, reply *httptest.ResponseRecorder, want domain.Code) {
		t.Helper()
		got := libraryToolPayload[domain.Problem](t, libraryResponse[libraryRPCResult](t, reply, http.StatusOK), true)
		if got.Code != want {
			t.Errorf("%s returned %s, want %s", label, string(got.Code), string(want))
		}
	}

	origin := f.message(t, domain.MessageInput{Content: "目标：核对旧版 CSV 导出", Routing: domain.RoutePublic}, key("experience goal")).Message
	confirm := f.message(t, domain.MessageInput{Content: "确认：保留旧版导出器", ReplyToMessageID: origin.ID,
		Routing: domain.RoutePublic}, key("experience confirmation")).Message
	if _, err := f.s.SavePolicy(f.ctx, origin.Scope, domain.PolicyInput{Tier: domain.ChatOnly, Enabled: true,
		AllowPreparation: true, AllowAutoText: true}, key("allow experience text task")); err != nil {
		t.Fatal(err)
	}
	work := f.routedMessage(t, domain.MessageInput{Content: "请核对旧版 CSV 导出", ThreadID: origin.ThreadID,
		RecipientMemberIDs: []domain.ID{owner.ID}}, key("experience start"), fixtureRouteSpec{Intent: routeproposal.RequestWork, Goal: "核对旧版 CSV 导出"})
	if work.Task == nil {
		t.Fatal("chat did not admit the fixture task")
	}
	token := nextToken()
	args := domain.ToolRecordExperienceInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "record"}, Problem: "旧版 CSV 导出",
		Decision: "保留旧版导出器", Component: "csv", ApplicableVersion: "v2", OriginalMessageID: origin.ID, ConfirmationMessageID: confirm.ID}
	first := call(token, domain.ToolRecordExperience, args)
	item := toolResponse[domain.ProjectExperience](t, first)
	if item.ID == "" || item.ProjectID != f.scope.ProjectID || item.ChannelID != f.scope.ChannelID || item.ThreadID != origin.ThreadID ||
		item.TaskID != work.Task.ID || item.ConfirmationMessageID != confirm.ID {
		t.Fatalf("new experience lost the active task's scope or evidence: %+v", item)
	}
	t.Log("new experience was recorded in the active task's scope")

	sub := toolResponse[domain.Submission](t, call(token, domain.ToolSubmitResult, domain.ToolSubmitInput{
		ToolWrite: domain.ToolWrite{IdempotencyKey: "submit"}, TaskID: work.Task.ID, Summary: "已核对旧版 CSV"}))
	taskPath := channelAPI(f.scope) + "/tasks/" + string(work.Task.ID)
	libraryResponse[domain.Review](t, libraryRequest(t, server, http.MethodPost, taskPath+"/reviews", "accept", "",
		domain.ReviewInput{SubmissionID: sub.ID, Outcome: domain.ReviewAccepted}), http.StatusCreated)
	if got := call(token, domain.ToolRecordExperience, args); got.Code != first.Code || !bytes.Equal(got.Body.Bytes(), first.Body.Bytes()) {
		t.Errorf("experience replay after acceptance = HTTP %d %s, want original receipt %s", got.Code, got.Body, first.Body)
	} else {
		t.Log("experience replay after acceptance returned the original response byte for byte")
	}
	changed := args
	changed.Decision = "切换到新版导出器"
	denied("changed payload after acceptance", call(token, domain.ToolRecordExperience, changed), domain.Conflict)
	changed.IdempotencyKey = "new-experience"
	denied("new write after acceptance", call(token, domain.ToolRecordExperience, changed), domain.PreconditionFailed)
	denied("search after acceptance", call(token, domain.ToolSearchExperiences, domain.ToolSearchExperiencesInput{}), domain.PreconditionFailed)

	memberPath := channelAPI(f.scope) + "/members/" + string(owner.ID)
	revoked := member
	revoked.Tools = []domain.ToolName{domain.ToolSubmitResult}
	libraryResponse[domain.Member](t, libraryRequest(t, server, http.MethodPatch, memberPath, "revoke", "", revoked), http.StatusOK)
	denied("replay with the experience tool revoked", call(token, domain.ToolRecordExperience, args), domain.Forbidden)
	libraryResponse[domain.Member](t, libraryRequest(t, server, http.MethodPatch, memberPath, "restore", "", member), http.StatusOK)
	sliceRequest(t, server.Handler, http.MethodDelete, memberPath, nil, "leave", http.StatusOK, nil)
	denied("replay after the member left", call(token, domain.ToolRecordExperience, args), domain.Forbidden)

	otherInput := member
	otherInput.Name = "其他成员"
	other, err := f.s.SaveMember(f.ctx, f.scope, "", otherInput, key("other experience member"))
	if err != nil {
		t.Fatal(err)
	}
	otherTopic := f.fixtureTopic(t, "整理其他资料", "other experience topic")
	f.message(t, domain.MessageInput{ThreadID: otherTopic.ThreadID, Content: "新话题：整理其他资料", RecipientMemberIDs: []domain.ID{other.ID},
		Routing: domain.RouteDirect}, key("other experience turn"))
	denied("replay from another member and thread", call(nextToken(), domain.ToolRecordExperience, args), domain.NotFound)

	stored := libraryResponse[domain.Page[domain.ProjectExperience]](t, libraryRequest(t, server, http.MethodGet, experiencePath(f), "", "", nil), http.StatusOK)
	if len(stored.Items) != 1 || stored.Items[0].ID != item.ID {
		t.Fatalf("experience list after replay and denied writes = %+v, want only %s", stored.Items, item.ID)
	}
	finish()
	waitProviderRun(t, f, owner.ID, domain.RunSucceeded)
	if got := call(token, domain.ToolRecordExperience, args); got.Code != http.StatusUnauthorized {
		t.Errorf("replay after the turn ended = HTTP %d %s, want HTTP 401", got.Code, got.Body)
	}
}
