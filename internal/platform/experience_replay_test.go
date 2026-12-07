package platform_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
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
	args := domain.ToolRecordExperienceInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "request-confirmation"}, Problem: "旧版 CSV 导出",
		Decision: "保留旧版导出器", Component: "csv", ApplicableVersion: "v2", OriginalMessageID: origin.ID}

	staleSource := f.message(t, domain.MessageInput{Content: "旧导出器仍供旧版工具使用", ThreadID: origin.ThreadID,
		Routing: domain.RoutePublic}, key("experience source to correct")).Message
	staleArgs := args
	staleArgs.IdempotencyKey, staleArgs.OriginalMessageID = "request-before-correction", staleSource.ID
	stale := pendingExperienceConfirmation(t, call(token, domain.ToolRecordExperience, staleArgs), staleSource, staleArgs)
	const inboxPath = "/api/v1/me/pending-decisions"
	pendingInbox := func() domain.Page[domain.Decision] {
		return libraryResponse[domain.Page[domain.Decision]](t,
			libraryRequest(t, server, http.MethodGet, inboxPath, "", "", nil), http.StatusOK)
	}
	if !slices.ContainsFunc(pendingInbox().Items, func(d domain.Decision) bool {
		return d.ID == stale.ID && strings.Contains(d.Question.Facts, staleSource.Content)
	}) {
		t.Fatal("local user could not see the original message on the pending confirmation")
	}
	destination := f.fixtureTopic(t, "另一期导出", "experience correction topic")
	for _, thread := range []domain.ID{destination.ThreadID, origin.ThreadID} {
		if _, err := f.s.CorrectThread(f.ctx, f.scope, domain.ThreadCorrectionInput{MessageID: staleSource.ID, ThreadID: thread},
			key("correct experience source "+string(thread))); err != nil {
			t.Fatal(err)
		}
	}
	staleAnswer := libraryRequest(t, server, http.MethodPost, experienceConfirmationAnswerPath(stale.ID), "confirm-after-correction", "",
		domain.AnswerInput{Version: stale.Version, OptionIndex: new(int)})
	if staleAnswer.Code != http.StatusPreconditionFailed {
		t.Fatalf("confirmation after moving the source out and back returned HTTP %d: %s", staleAnswer.Code, staleAnswer.Body.String())
	}
	if slices.ContainsFunc(pendingInbox().Items, func(d domain.Decision) bool { return d.ID == stale.ID }) {
		t.Fatal("moving the original message out and back restored the stale pending confirmation")
	}

	request := call(token, domain.ToolRecordExperience, args)
	pending := pendingExperienceConfirmation(t, request, origin, args)
	if replay := call(token, domain.ToolRecordExperience, args); replay.Code != request.Code || !bytes.Equal(replay.Body.Bytes(), request.Body.Bytes()) {
		t.Fatalf("proposal replay = HTTP %d %s, want the original pending decision %s", replay.Code, replay.Body, request.Body)
	}
	confirmation := libraryResponse[domain.Decision](t, libraryRequest(t, server, http.MethodPost, experienceConfirmationAnswerPath(pending.ID),
		"confirm-experience", "", domain.AnswerInput{Version: pending.Version, OptionIndex: new(int)}), http.StatusOK)
	if confirmation.Status != domain.DecisionAnswered || confirmation.AnswerMessageID == "" {
		t.Fatalf("experience was not confirmed by an explicit decision: %+v", confirmation)
	}
	args.IdempotencyKey, args.ConfirmationMessageID = "record", confirmation.AnswerMessageID
	first := call(token, domain.ToolRecordExperience, args)
	item := toolResponse[domain.ProjectExperience](t, first)
	if item.ID != pending.ID || item.ProjectID != f.scope.ProjectID || item.ChannelID != f.scope.ChannelID || item.ThreadID != origin.ThreadID ||
		item.TaskID != work.Task.ID || item.ConfirmationMessageID != confirmation.AnswerMessageID {
		t.Fatalf("confirmed experience lost the active task's scope or evidence: %+v", item)
	}

	sub := toolResponse[domain.Submission](t, call(token, domain.ToolSubmitResult, domain.ToolSubmitInput{
		ToolWrite: domain.ToolWrite{IdempotencyKey: "submit"}, Summary: "已核对旧版 CSV"}))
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
