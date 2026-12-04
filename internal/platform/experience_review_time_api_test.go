package platform_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestProjectExperienceFiltersLegacyEarlyReview(t *testing.T) {
	f := newFixture(t)
	api, path, channel := libraryAPI(t, f), experiencePath(f), channelAPI(f.scope)
	post := func(key string, in domain.MessageInput) domain.Message {
		t.Helper()
		return libraryResponse[domain.MessageResult](t, libraryRequest(t, api, http.MethodPost, channel+"/messages", key, "", in), http.StatusCreated).Message
	}
	original := post("source", domain.MessageInput{Content: "新话题：核对旧版 CSV。", ThreadID: f.fixtureTopic(t, "核对旧版 CSV", "review source").ThreadID, Routing: domain.RoutePublic})
	task := libraryResponse[domain.Task](t, libraryRequest(t, api, http.MethodPost, channel+"/tasks", "task", "",
		domain.TaskInput{Title: "核对旧版 CSV", Acceptance: "保持旧列顺序", ThreadID: original.ThreadID}), http.StatusCreated)
	later := post("later", domain.MessageInput{Content: "讨论下一次导出的兼容性。", ThreadID: original.ThreadID, Routing: domain.RoutePublic})
	confirmation := post("confirm", domain.MessageInput{Content: "确认：保持旧列顺序。", ReplyToMessageID: later.ID, Routing: domain.RoutePublic})
	retirement := post("retire", domain.MessageInput{Content: "决定：停用错误收录。", ReplyToMessageID: later.ID, Routing: domain.RoutePublic})
	target := post("target", domain.MessageInput{Content: "新话题：新版导出的排查。", ThreadID: f.fixtureTopic(t, "新版导出的排查", "review target").ThreadID, Routing: domain.RoutePublic})
	member := f.member(t, "接手成员", domain.Permanent)
	reviewAt := later.CreatedAt.Add(-time.Nanosecond)
	if !original.CreatedAt.Before(reviewAt) {
		t.Fatal("expected the original message to precede the fixture review")
	}
	attempt := domain.Attempt{ID: "legacy-attempt", ProjectID: task.ProjectID, ChannelID: task.ChannelID, TaskID: task.ID,
		TaskRevision: task.Revision, ActorID: domain.LocalUser, State: domain.RunSucceeded, CreatedAt: reviewAt, UpdatedAt: reviewAt}
	sub := domain.Submission{ID: "legacy-submission", TaskID: task.ID, TaskRevision: task.Revision, SubmittedBy: domain.LocalUser,
		SubmissionInput: domain.SubmissionInput{AttemptID: attempt.ID, Summary: "保持旧列顺序"}, CreatedAt: reviewAt}
	review := domain.Review{ID: "legacy-review", TaskID: task.ID, TaskRevision: task.Revision, ReviewedBy: domain.LocalUser,
		ReviewInput: domain.ReviewInput{SubmissionID: sub.ID, Outcome: domain.ReviewAccepted}, CreatedAt: reviewAt}
	input := experienceInput(later, domain.Message{}, "历史验收顺序 edge-csv")
	input.Decision, input.TaskID, input.SubmissionID, input.ReviewID = sub.Summary, task.ID, sub.ID, review.ID
	stale := domain.ProjectExperience{ID: "legacy-review-z-invalid", ProjectID: task.ProjectID, ExperienceInput: input,
		ConfirmedAt: reviewAt, SelectedAt: confirmation.CreatedAt.Add(time.Nanosecond)}
	historic := stale
	historic.ID, historic.Problem, historic.OriginalMessageID = "legacy-review-historic", "原讨论早于验收", original.ID
	equal := stale
	equal.ID, equal.OriginalMessageID = "legacy-review-equal", "legacy-message-equal"
	chat := stale
	chat.ID, chat.Problem, chat.ConfirmationMessageID, chat.ConfirmedAt = "legacy-review-chat", "原讨论后的人工回复", confirmation.ID, confirmation.CreatedAt
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		if _, err := tx.InsertMessage(domain.Message{ID: equal.OriginalMessageID, Scope: original.Scope, SenderID: domain.LocalUser,
			SourceKind: domain.SourceUser, Content: "同一时刻留下的讨论。", CreatedAt: reviewAt}); err != nil {
			return err
		}
		if err := tx.SaveAttempt(attempt); err != nil {
			return err
		}
		if err := tx.InsertSubmission(original.Scope, sub); err != nil {
			return err
		}
		if err := tx.InsertReview(original.Scope, review); err != nil {
			return err
		}
		for _, item := range []domain.ProjectExperience{stale, historic, equal, chat} {
			if err := tx.SaveExperience(item); err != nil {
				return err
			}
		}
		at := target.CreatedAt.Add(time.Nanosecond)
		notice, err := tx.InsertMessage(domain.Message{ID: "legacy-share", Scope: target.Scope, SenderID: domain.LocalUser,
			SourceKind: domain.SourcePolicy, Content: "请查看本次分享的项目经验，核对适用范围和出处。", CreatedAt: at})
		if err != nil {
			return err
		}
		delivery := domain.Delivery{ID: "legacy-share-delivery", Scope: target.Scope, MessageID: notice.ID,
			RecipientMemberID: member.ID, State: domain.DeliveryQueued, CreatedAt: at}
		if err := tx.InsertDelivery(delivery); err != nil {
			return err
		}
		return tx.SaveWakeup(domain.Wakeup{ID: "legacy-share-wakeup", Scope: target.Scope, DeliveryID: delivery.ID,
			MemberID: member.ID, Reason: "experience:" + string(stale.ID), State: domain.WakeupPending, CreatedAt: at, UpdatedAt: at})
	}); err != nil {
		t.Fatal(err)
	}
	input.Problem, input.Decision = "人工重新确认", "手工核对可保留旧列顺序"
	manual := libraryResponse[domain.ProjectExperience](t, libraryRequest(t, api, http.MethodPost, path, "manual", "", input), http.StatusCreated)
	if !manual.ConfirmedAt.Equal(manual.SelectedAt) || !later.CreatedAt.Before(manual.ConfirmedAt) || manual.ReviewID != review.ID {
		t.Fatalf("manual confirmation lost its selection time or supporting review: %+v", manual)
	}
	want := []domain.ID{historic.ID, equal.ID, chat.ID, manual.ID}
	slices.Sort(want)
	check := func(label string, items []domain.ProjectExperience) {
		t.Helper()
		got := make([]domain.ID, 0, len(items))
		for _, item := range items {
			got = append(got, item.ID)
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s returned %v, want %v", label, got, want)
		} else {
			t.Logf("%s kept historical, same-time, chat-confirmed and explicitly selected experiences", label)
		}
	}
	list := func(query string) domain.Page[domain.ProjectExperience] {
		t.Helper()
		return libraryResponse[domain.Page[domain.ProjectExperience]](t, libraryRequest(t, api, http.MethodGet, path+query, "", "", nil), http.StatusOK)
	}
	check("REST list", list("").Items)
	page := list("?q=edge-csv&limit=1")
	if len(page.Items) != 1 || page.Items[0].ID != equal.ID || page.NextCursor != "" {
		t.Errorf("REST page should contain only the valid experience at the review timestamp: %+v", page)
	}

	ready, release := make(chan struct{}, 1), make(chan struct{})
	defer close(release)
	f.p.run = func(ctx context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		if err := emit(domain.ProviderEvent{Process: &process}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		ready <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	next := func(wantThread domain.ID) domain.RunRequest {
		t.Helper()
		run := nextRun(t, f.p)
		select {
		case <-ready:
		case <-time.After(4 * time.Second):
			t.Fatal("offline provider did not expose an active execution")
		}
		id, err := f.s.AuthenticateMember(f.ctx, run.MCPToken)
		if err != nil || id.ThreadID != wantThread {
			t.Fatalf("provider bound to topic %q with %v, want %s", id.ThreadID, err, wantThread)
		}
		return run
	}
	call := func(run domain.RunRequest, name domain.ToolName, args any) libraryRPCResult {
		t.Helper()
		return libraryResponse[libraryRPCResult](t, libraryRequest(t, api, http.MethodPost, domain.MemberMCPPath, "", run.MCPToken, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args},
		}), http.StatusOK)
	}
	promptItems := func(run domain.RunRequest) []domain.ProjectExperience {
		t.Helper()
		var packet struct {
			ThreadState struct {
				Experience []domain.ProjectExperience `json:"experience"`
			} `json:"thread_state"`
		}
		if err := json.Unmarshal([]byte(run.Prompt), &packet); err != nil {
			t.Fatal(err)
		}
		return packet.ThreadState.Experience
	}
	shared := next(target.ThreadID)
	if items := promptItems(shared); len(items) != 0 {
		t.Errorf("previously queued cross-topic share exposed %d experiences", len(items))
	}
	history := libraryToolPayload[domain.Page[domain.Message]](t, call(shared, domain.ToolReadHistory,
		domain.ToolReadHistoryInput{MessageID: later.ID}), false)
	if len(history.Items) != 0 {
		t.Error("previously queued share granted a read of the rejected experience's source message")
	} else {
		t.Log("previously queued share could not expose cross-topic history")
	}
	release <- struct{}{}
	post("source-run", domain.MessageInput{Content: "请核对可复用经验。", ThreadID: original.ThreadID,
		RecipientMemberIDs: []domain.ID{member.ID}, Routing: domain.RouteDirect})
	run := next(original.ThreadID)
	check("source-topic prompt", promptItems(run))
	found := libraryToolPayload[domain.Page[domain.ProjectExperience]](t, call(run, domain.ToolSearchExperiences, domain.ToolSearchExperiencesInput{}), false)
	check("MCP search", found.Items)

	share := domain.ShareExperienceInput{ThreadID: target.ThreadID, RecipientMemberID: member.ID}
	if reply := libraryRequest(t, api, http.MethodPost, path+"/"+string(stale.ID)+"/share", "share-stale", "", share); reply.Code != http.StatusPreconditionFailed {
		t.Errorf("new share of the rejected experience returned HTTP %d, want HTTP 412", reply.Code)
	}
	retired := libraryResponse[domain.ProjectExperience](t, libraryRequest(t, api, http.MethodPost, path+"/"+string(stale.ID)+"/retire", "retire-stale", "",
		domain.RetireExperienceInput{RetirementMessageID: retirement.ID}), http.StatusOK)
	if !retired.ConfirmedAt.Equal(stale.ConfirmedAt) || !retired.SelectedAt.Equal(stale.SelectedAt) || retired.RetiredAt == nil ||
		retired.Retirement == nil || retired.Retirement.RetirementMessageID != retirement.ID {
		t.Fatalf("explicit retirement lost the legacy evidence or its recorded decision: %+v", retired)
	}
	t.Log("explicit retirement retained the legacy confirmation and selection timestamps")
}
