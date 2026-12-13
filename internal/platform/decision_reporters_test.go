package platform_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
)

func sharedGapRuns(t *testing.T) (collaborationFixture, taskRun, taskRun) {
	t.Helper()
	f := newFixture(t)
	one := f.member(t, "告警验证成员", domain.Permanent)
	two := f.member(t, "样本核对成员", domain.Permanent)
	trigger := f.message(t, domain.MessageInput{Content: "核对周末样本范围",
		RecipientMemberIDs: []domain.ID{one.ID, two.ID}}, key("discuss shared gap"))
	scope := trigger.Message.Scope
	server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: httpapi.DefaultAddress}, f.s, nil)
	if err != nil {
		t.Fatal(err)
	}
	api := collaborationFixture{fixture: f, server: server, running: make(chan taskRun, 4)}
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		native := "stub-" + string(req.SessionID)
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: native}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return domain.ExecutionReceipt{}, err
		}
		run := taskRun{request: req, identity: id, release: make(chan struct{})}
		api.running <- run
		select {
		case <-run.release:
		case <-ctx.Done():
		}
		finished := time.Now().UTC()
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, NativeSessionID: native, AcceptedAt: &at, FinishedAt: &finished}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	original, remaining := api.next(t), api.next(t)
	if original.identity.Scope != scope || remaining.identity.Scope != scope || original.identity.MemberID == remaining.identity.MemberID ||
		original.identity.TaskID != "" || remaining.identity.TaskID != "" {
		t.Fatal("expected two ordinary member runs in the same channel")
	}
	return api, original, remaining
}

const sharedGapQuestion = "是否纳入周末样本？"

func reportSharedGap(t *testing.T, api collaborationFixture, run taskRun, facts, mutation string) domain.Decision {
	t.Helper()
	args := fmt.Sprintf(`{"question":%q,"facts":%q,"idempotency_key":%q}`, sharedGapQuestion, facts, mutation)
	return toolResponse[domain.Decision](t, api.tool(run, domain.MemberMCPPath, string(domain.ToolProposeTaskDecision), args))
}

func leaveGapReporter(t *testing.T, api collaborationFixture, run taskRun) {
	t.Helper()
	path := channelAPI(run.identity.Scope) + "/members/" + string(run.identity.MemberID)
	left := response[domain.Member](t, api.request(http.MethodDelete, path, "", "leave-"+string(run.identity.MemberID), ""), http.StatusOK)
	if left.Status != domain.MemberLeft {
		t.Fatalf("member remained %s", left.Status)
	}
}

func sharedGapInbox(t *testing.T, api collaborationFixture) []domain.Decision {
	t.Helper()
	return response[domain.Page[domain.Decision]](t, api.request(http.MethodGet, "/api/v1/me/pending-decisions", "", "", ""), http.StatusOK).Items
}

func TestConsoleSharedGapRebindsAfterReporterLeaves(t *testing.T) {
	api, original, remaining := sharedGapRuns(t)
	scope := original.identity.Scope
	first := reportSharedGap(t, api, original, "已核对工作日", "first-gap")
	second := reportSharedGap(t, api, remaining, "已核对工作日", "second-gap")
	for _, mutation := range []string{"second-gap", "same-gap-again"} {
		if retry := reportSharedGap(t, api, remaining, "已核对工作日", mutation); retry.ID != second.ID || retry.Version != second.Version {
			t.Fatalf("second report retry changed decision %s version %d", retry.ID, retry.Version)
		}
	}
	if pending := sharedGapInbox(t, api); len(pending) != 1 || pending[0].ID != first.ID || second.ID != first.ID ||
		pending[0].OwnerMemberID != original.identity.MemberID || pending[0].Version != first.Version ||
		first.AuthorMemberID != original.identity.MemberID || first.AuthorTurnID != original.identity.TurnID {
		t.Fatalf("expected one gap with its original owner and version before exit, got %+v", pending)
	}
	close(remaining.release)
	waitFor(t, func() bool {
		run, err := api.s.AgentRun(api.ctx, remaining.identity.TurnID)
		return err == nil && run.State == domain.RunSucceeded
	})
	events := consoleEvents(t, api.fixture, scope)
	leaveGapReporter(t, api, original)
	if updates := countConsoleDecisionEvents(events, first.ID); updates != 1 {
		t.Fatalf("member exit published %d scoped updates for the decision, want 1", updates)
	}
	pending := sharedGapInbox(t, api)
	if len(pending) != 1 {
		t.Fatalf("leaving the original reporter removed the shared gap from the inbox: got %d pending items, want 1", len(pending))
	}
	rebound := pending[0]
	if rebound.ID != first.ID || rebound.Scope != scope || rebound.OwnerMemberID != remaining.identity.MemberID || rebound.Version != first.Version+1 ||
		rebound.SourceMessageID != first.SourceMessageID || rebound.AuthorMemberID != first.AuthorMemberID || rebound.AuthorTurnID != first.AuthorTurnID {
		t.Fatalf("shared gap did not retain its scope and provenance while reassigning the owner: %+v", rebound)
	}
	const reply = "这次只看工作日"
	answerPath := "/api/v1/me/decisions/" + string(first.ID) + "/answer"
	answer := func(version int64, mutation string) *httptest.ResponseRecorder {
		return api.request(http.MethodPost, answerPath, fmt.Sprintf(`{"version":%d,"text":%q}`, version, reply), mutation, "")
	}
	response[map[string]any](t, answer(first.Version, "stale-answer"), http.StatusPreconditionFailed)
	answerReceipt := response[domain.Decision](t, answer(rebound.Version, "answer-gap"), http.StatusOK)
	retry := response[domain.Decision](t, answer(rebound.Version, "answer-gap"), http.StatusOK)
	anotherKey := response[domain.Decision](t, answer(rebound.Version, "second-answer"), http.StatusOK)
	if anotherKey.AnswerID != answerReceipt.AnswerID || anotherKey.AnswerMessageID != answerReceipt.AnswerMessageID {
		t.Fatalf("duplicate answer created another receipt: %+v", anotherKey)
	}
	changed := api.request(http.MethodPost, answerPath, fmt.Sprintf(`{"version":%d,"text":"周末也纳入"}`, rebound.Version), "different-answer", "")
	response[map[string]any](t, changed, http.StatusPreconditionFailed)
	if answerReceipt.Status != domain.DecisionAnswered || answerReceipt.AnswerID == "" || answerReceipt.AnswerID != retry.AnswerID ||
		answerReceipt.AnswerMessageID == "" || answerReceipt.AnswerMessageID != retry.AnswerMessageID || len(sharedGapInbox(t, api)) != 0 {
		t.Fatalf("expected one replayable answer receipt, got %+v and %+v", answerReceipt, retry)
	}
	close(original.release)
	resumed := api.next(t)
	runPath := "/api/v1/me/agent-runs/" + string(resumed.identity.TurnID)
	run := response[domain.AgentRun](t, api.request(http.MethodGet, runPath, "", "", ""), http.StatusOK)
	if run.MemberID != remaining.identity.MemberID || run.Scope != scope || run.Trigger == nil || run.Trigger.ID != answerReceipt.AnswerMessageID ||
		run.Trigger.Content != reply || run.Trigger.ReplyToMessageID != first.SourceMessageID {
		t.Fatalf("the answer did not reach the replacement in the original channel with the original citation: %+v", run)
	}
	close(resumed.release)
	channel := channelAPI(scope)
	history := response[domain.Page[domain.Message]](t, api.request(http.MethodGet, channel+"/history", "", "", ""), http.StatusOK)
	sources := make(map[domain.ID]domain.Message)
	replies := 0
	for _, message := range history.Items {
		if message.Content == sharedGapQuestion && message.SourceKind == domain.SourceMember {
			if _, duplicate := sources[message.SenderID]; duplicate {
				t.Fatalf("report retry duplicated source from member %s", message.SenderID)
			}
			sources[message.SenderID] = message
		}
		if message.Content == reply {
			replies++
		}
	}
	if len(sources) != 2 || sources[original.identity.MemberID].ID != first.SourceMessageID || sources[remaining.identity.MemberID].ID == "" || replies != 1 {
		t.Fatalf("expected both member sources and one answer, got %d sources and %d answers", len(sources), replies)
	}
	if err := api.db.Update(api.ctx, func(tx domain.Transaction) error {
		report, err := tx.CurrentDecisionReport(first.ID, remaining.identity.MemberID)
		if err == nil && (report.DecisionVersion != first.Version || report.MemberID != remaining.identity.MemberID ||
			report.TurnID != remaining.identity.TurnID || report.SourceMessageID != sources[remaining.identity.MemberID].ID) {
			t.Fatalf("co-reporter source lost its authenticated run or reported version: %+v", report)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	deliveries := make(map[domain.ID]domain.Delivery)
	if err := api.db.View(api.ctx, func(r domain.Reader) error {
		for _, event := range drainConsoleEvents(events) {
			if event.Type != domain.EventDelivery {
				continue
			}
			delivery, err := r.Delivery(scope, event.EntityID)
			if err != nil {
				return err
			}
			if delivery.MessageID == answerReceipt.AnswerMessageID {
				deliveries[delivery.ID] = delivery
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(deliveries) != 1 || deliveries[run.DeliveryID].RecipientMemberID != remaining.identity.MemberID {
		t.Fatalf("answer should have exactly one persisted delivery to the replacement, got %+v", deliveries)
	}
}

func TestConsoleSharedGapWithdrawsWithoutEligibleReporter(t *testing.T) {
	for _, reason := range []string{"co-reporter left", "different channel with same display name", "question changed and reverted"} {
		t.Run(reason, func(t *testing.T) {
			api, original, remaining := sharedGapRuns(t)
			first := reportSharedGap(t, api, original, "已核对工作日", "first-gap")
			second := reportSharedGap(t, api, remaining, "已核对工作日", "second-gap")
			if first.ID != second.ID {
				t.Fatal("expected one shared decision before invalidating the second report")
			}
			latest := first
			switch reason {
			case "co-reporter left":
				leaveGapReporter(t, api, remaining)
			case "different channel with same display name":
				memberPage, err := api.s.Members(api.ctx, remaining.identity.Scope, domain.PageQuery{})
				if err != nil {
					t.Fatal(err)
				}
				var name string
				for _, member := range memberPage.Items {
					if member.ID == remaining.identity.MemberID {
						name = member.Name
						break
					}
				}
				if name == "" {
					t.Fatal("missing original co-reporter")
				}
				foreign := sliceChannel(t, api.fixture, true)
				if _, err := api.s.SaveMember(api.ctx, foreign.scope, remaining.identity.MemberID, domain.MemberInput{
					Name: name, ProviderID: "test", Lifecycle: domain.Temporary,
				}, key("foreign update")); !errors.Is(err, domain.NotFound) && !errors.Is(err, domain.Forbidden) {
					t.Fatalf("foreign channel could change the co-reporter: %v", err)
				}
				other := foreign.member(t, name, domain.Temporary)
				if other.ChannelID != foreign.scope.ChannelID || other.ID == remaining.identity.MemberID {
					t.Fatalf("foreign member reused the original reporter identity: %+v", other)
				}
				leaveGapReporter(t, api, remaining)
			case "question changed and reverted":
				reportSharedGap(t, api, original, "工作日数据需要复查", "revised-gap")
				latest = reportSharedGap(t, api, original, "已核对工作日", "reverted-gap")
				if latest.ID != first.ID || latest.Version != first.Version+2 {
					t.Fatalf("revised and reverted question did not advance its version twice: %+v", latest)
				}
			}
			if pending := sharedGapInbox(t, api); len(pending) != 1 || pending[0].ID != latest.ID ||
				pending[0].OwnerMemberID != original.identity.MemberID || pending[0].Version != latest.Version {
				t.Fatalf("expected the original owner to remain assigned until exit, got %+v", pending)
			}
			leaveGapReporter(t, api, original)
			if pending := sharedGapInbox(t, api); len(pending) != 0 {
				t.Fatalf("expected no gap with an eligible reporter, got %+v", pending)
			}
			if err := api.db.View(api.ctx, func(r domain.Reader) error {
				withdrawn, err := r.Decision(first.ID)
				if err == nil && (withdrawn.Status != domain.DecisionWithdrawn || withdrawn.WithdrawnAt == nil ||
					withdrawn.SourceMessageID != first.SourceMessageID || withdrawn.Version != latest.Version) {
					t.Fatalf("shared gap withdrawal lost its version or original source: %+v", withdrawn)
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := api.s.AnswerDecision(api.ctx, first.ID, domain.AnswerInput{Version: latest.Version, Text: "只看工作日"}, key("withdrawn reply")); !errors.Is(err, domain.PreconditionFailed) {
				t.Fatalf("withdrawn decision accepted a reply: %v", err)
			}
		})
	}
}

func TestConsoleSharedGapKeepsDifferentFactsSeparate(t *testing.T) {
	api, original, remaining := sharedGapRuns(t)
	first := reportSharedGap(t, api, original, "已核对工作日", "first-gap")
	second := reportSharedGap(t, api, remaining, "仅核对了周末", "second-gap")
	if first.ID == second.ID || len(sharedGapInbox(t, api)) != 2 {
		t.Fatal("the same question with different known facts must remain separate")
	}
	leaveGapReporter(t, api, original)
	if pending := sharedGapInbox(t, api); len(pending) != 1 || pending[0].ID != second.ID || pending[0].Version != second.Version {
		t.Fatalf("leaving the first reporter changed the unrelated version: %+v", pending)
	}
}
