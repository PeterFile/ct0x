package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/platform"
)

func startConsoleRun(t *testing.T, f fixture) domain.ExecutionIdentity {
	t.Helper()
	member := f.member(t, "调查成员", domain.Permanent)
	f.message(t, domain.MessageInput{Content: "看看当前情况", RecipientMemberIDs: []domain.ID{member.ID}}, key("console trigger"))
	startConsoleProvider(t, f)
	return nextConsoleRun(t, f)
}

func startConsoleProvider(t *testing.T, f fixture) {
	t.Helper()
	f.p.run = func(ctx context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		if err := emit(domain.ProviderEvent{AcceptedAt: &at}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		<-ctx.Done()
		return domain.ExecutionReceipt{State: domain.RunUnknown, Process: process}, ctx.Err()
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
}

func nextConsoleRun(t *testing.T, f fixture) domain.ExecutionIdentity {
	t.Helper()
	request := nextRun(t, f.p)
	var identity domain.ExecutionIdentity
	waitFor(t, func() bool {
		var err error
		identity, err = f.s.AuthenticateMember(f.ctx, request.MCPToken)
		if err != nil {
			return false
		}
		run, err := f.s.AgentRun(f.ctx, identity.TurnID)
		return err == nil && run.State == domain.RunRunning
	})
	return identity
}

func consoleREST(t *testing.T, f fixture, path string, out any) {
	t.Helper()
	api, err := httpapi.NewServerWithConfig(httpapi.Config{Address: httpapi.DefaultAddress}, f.s, nil)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "http://"+api.Addr+path, nil)
	res := httptest.NewRecorder()
	api.Handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("GET %s returned HTTP %d", path, res.Code)
	}
	if err := json.NewDecoder(res.Body).Decode(out); err != nil {
		t.Fatal(err)
	}
}

func TestConsoleRunPersistsMemberSpeechOnceAndNamesRunMember(t *testing.T) {
	f := newFixture(t)
	identity := startConsoleRun(t, f)
	send := domain.MemberCall{Name: domain.ToolSendMessage, PayloadSHA256: key("console progress").PayloadSHA256,
		Input: domain.ToolSendMessageInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "console progress"}, Content: "已核查原始记录"}}
	for range 2 {
		if _, err := f.s.CallMemberTool(f.ctx, identity, send); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.s.CallMemberTool(f.ctx, identity, domain.MemberCall{Name: domain.ToolPublishRunExplanation,
		PayloadSHA256: key("console explanation").PayloadSHA256, Input: domain.ToolExplanationInput{
			ToolWrite: domain.ToolWrite{IdempotencyKey: "console explanation"}, Text: "依据是原始记录"}}); err != nil {
		t.Fatal(err)
	}

	type runView struct {
		ID                  domain.ID        `json:"id"`
		MemberName          string           `json:"member_name"`
		Messages            []domain.Message `json:"messages"`
		PublicExplanationAt *time.Time       `json:"public_explanation_at"`
	}
	var page domain.Page[runView]
	consoleREST(t, f, "/api/v1/me/agent-runs?member_id="+string(identity.MemberID), &page)
	if len(page.Items) != 1 || page.Items[0].ID != identity.TurnID || page.Items[0].MemberName != "调查成员" {
		t.Error("运行列表缺少匹配成员及其显示名")
	}
	var detail runView
	consoleREST(t, f, "/api/v1/me/agent-runs/"+string(identity.TurnID), &detail)
	if len(detail.Messages) != 1 || detail.Messages[0].Content != "已核查原始记录" || detail.Messages[0].SenderID != identity.MemberID ||
		detail.PublicExplanationAt == nil || detail.Messages[0].CreatedAt.After(*detail.PublicExplanationAt) {
		t.Fatal("运行详情缺少去重后的发言或有序的说明时间")
	}
}

func TestConsoleCancellationAppearsForReconciliationWithLocksHeld(t *testing.T) {
	f := newFixture(t)
	identity := startConsoleRun(t, f)
	result, err := f.s.CancelAttempt(f.ctx, identity.ProjectID, identity.TurnID, key("console cancel"))
	if err != nil || result.State != domain.RunCancelRequested {
		t.Fatalf("request cancellation returned state %s, error %v", result.State, err)
	}
	attempts, err := f.s.UnknownAttempts(f.ctx, identity.Scope, domain.PageQuery{})
	if err != nil || len(attempts.Items) != 1 || attempts.Items[0].ID != identity.TurnID ||
		attempts.Items[0].State != domain.RunCancelRequested || attempts.Items[0].Process != process {
		t.Fatal("请求取消后，应保留可核验的待对账记录")
	}
	in := domain.ReconcileInput{Process: process, Mode: domain.ReconcileNoWriteOps}
	if _, err := f.s.ReconcileAttempt(f.ctx, identity.ProjectID, identity.TurnID, in, key("console reconcile")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("live process reconciliation returned %v", err)
	}
	f.p.inspect.Store(domain.ProcessAbsent)
	resolved, err := f.s.ReconcileAttempt(f.ctx, identity.ProjectID, identity.TurnID, in, key("console reconcile"))
	if err != nil || resolved.Attempt.State != domain.RunAbortedAfterCrash || resolved.AuditID == "" {
		t.Fatalf("absent process reconciliation returned %s, error %v", resolved.Attempt.State, err)
	}
}

func consoleQuestion(t *testing.T, f fixture, identity domain.ExecutionIdentity, taskID domain.ID, facts, mutation string) domain.Decision {
	t.Helper()
	d, err := f.s.CallMemberTool(f.ctx, identity, domain.MemberCall{Name: domain.ToolProposeTaskDecision, PayloadSHA256: key(mutation).PayloadSHA256,
		Input: domain.ToolProposeDecisionInput{ToolWrite: domain.ToolWrite{IdempotencyKey: mutation}, TaskID: taskID,
			Question: "是否纳入周末样本？", Facts: facts}})
	if err != nil {
		t.Fatal(err)
	}
	return d.(domain.Decision)
}

func TestConsoleCoalescesPendingQuestionAndVersionsMaterialChange(t *testing.T) {
	f := newFixture(t)
	identity := startConsoleRun(t, f)
	first := consoleQuestion(t, f, identity, "", "已核对工作日", "console question")
	second := consoleQuestion(t, f, identity, "", "已核对工作日", "same console question")
	changed := consoleQuestion(t, f, identity, "", "另有一份周末样本", "changed console question")
	if first.ID != second.ID || second.ID != changed.ID || second.Version != 1 || changed.Version != 2 ||
		first.SourceMessageID != changed.SourceMessageID {
		t.Fatal("同一决定应保留原事项与来源，仅在已知事实变化时递增版本")
	}
	pending, err := f.s.PendingDecisions(f.ctx, identity.Scope, domain.PageQuery{})
	if err != nil || len(pending.Items) != 1 || pending.Items[0].Version != changed.Version {
		t.Fatal("收件箱应只有一个仍有效的决定版本")
	}
	if _, err := f.s.AnswerDecision(f.ctx, first.ID, domain.AnswerInput{Version: first.Version, Text: "只看工作日"}, key("old question")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("old answer returned %v", err)
	}
}

func TestConsoleDistinctTurnsWithSameQuestionAndDifferentFactsKeepSeparateDecisions(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "审核成员", domain.Permanent)
	releases := make(chan chan struct{}, 4)
	f.p.run = func(ctx context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		if err := emit(domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: "console-turns"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		done := make(chan struct{})
		releases <- done
		select {
		case <-done:
		case <-ctx.Done():
			return domain.ExecutionReceipt{State: domain.RunUnknown, Process: process}, ctx.Err()
		}
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, NativeSessionID: "console-turns", AcceptedAt: &at, FinishedAt: &at}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	firstMsg := f.message(t, domain.MessageInput{Content: "审核第一份材料", RecipientMemberIDs: []domain.ID{member.ID}}, key("turn-1"))
	scope := firstMsg.Message.Scope
	turn1 := nextConsoleRun(t, f)
	rel1 := <-releases
	propose := func(id domain.ExecutionIdentity, facts, mutation string) domain.Decision {
		t.Helper()
		res, err := f.s.CallMemberTool(f.ctx, id, domain.MemberCall{
			Name:          domain.ToolProposeTaskDecision,
			PayloadSHA256: key(mutation).PayloadSHA256,
			Input: domain.ToolProposeDecisionInput{
				ToolWrite: domain.ToolWrite{IdempotencyKey: mutation},
				Question:  "是否批准？",
				Facts:     facts,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return res.(domain.Decision)
	}
	finance := propose(turn1, "财务报表数据已核对", "finance-decision")
	close(rel1)
	waitProviderRun(t, f, member.ID, domain.RunSucceeded)

	f.message(t, domain.MessageInput{ThreadID: scope.ThreadID, Content: "审核第二份材料", RecipientMemberIDs: []domain.ID{member.ID}}, key("turn-2"))
	turn2 := nextConsoleRun(t, f)
	rel2 := <-releases
	support := propose(turn2, "客服样本数据已核对", "support-decision")
	close(rel2)
	waitFor(t, func() bool {
		run, err := f.s.AgentRun(f.ctx, turn2.TurnID)
		return err == nil && run.State == domain.RunSucceeded
	})
	if support.ID == finance.ID || support.SourceMessageID == finance.SourceMessageID || finance.Version != 1 || support.Version != 1 {
		t.Fatalf("distinct turns with different facts overwrote first decision: finance=%+v support=%+v", finance, support)
	}

	f.message(t, domain.MessageInput{ThreadID: scope.ThreadID, Content: "再次提醒第二份材料", RecipientMemberIDs: []domain.ID{member.ID}}, key("turn-3"))
	turn3 := nextConsoleRun(t, f)
	rel3 := <-releases
	duplicate := propose(turn3, "客服样本数据已核对", "support-duplicate")
	close(rel3)
	waitFor(t, func() bool {
		run, err := f.s.AgentRun(f.ctx, turn3.TurnID)
		return err == nil && run.State == domain.RunSucceeded
	})
	if duplicate.ID != support.ID || duplicate.Version != 1 {
		t.Fatalf("identical facts across turns did not coalesce: support=%+v duplicate=%+v", support, duplicate)
	}

	pending, err := f.s.PendingDecisions(f.ctx, scope, domain.PageQuery{})
	if err != nil || len(pending.Items) != 2 {
		t.Fatalf("expected 2 independent pending decisions, got %d (err=%v)", len(pending.Items), err)
	}
	if _, err := f.s.AnswerDecision(f.ctx, finance.ID, domain.AnswerInput{Version: finance.Version, Text: "批准财务报表"}, key("ans-finance")); err != nil {
		t.Fatalf("answer finance decision: %v", err)
	}
	if _, err := f.s.AnswerDecision(f.ctx, support.ID, domain.AnswerInput{Version: support.Version, Text: "批准客服样本"}, key("ans-support")); err != nil {
		t.Fatalf("answer support decision: %v", err)
	}
}

func TestConsoleTwoMembersCoalesceOneScopedGap(t *testing.T) {
	f := newFixture(t)
	one := f.member(t, "告警验证成员", domain.Permanent)
	two := f.member(t, "样本核对成员", domain.Permanent)
	trigger := f.message(t, domain.MessageInput{Content: "核对周末样本范围", Routing: domain.RouteDirect,
		RecipientMemberIDs: []domain.ID{one.ID, two.ID}}, key("discuss sample gap"))
	startConsoleProvider(t, f)
	firstRun, secondRun := nextConsoleRun(t, f), nextConsoleRun(t, f)
	if firstRun.MemberID == secondRun.MemberID || firstRun.Scope != trigger.Message.Scope || secondRun.Scope != firstRun.Scope ||
		firstRun.TaskID != "" || secondRun.TaskID != "" {
		t.Fatalf("expected two ordinary discussion runs in %v", trigger.Message.Scope)
	}
	first := consoleQuestion(t, f, firstRun, "", "已核对工作日", "first sample gap")
	second := consoleQuestion(t, f, secondRun, "", "已核对工作日", "second sample gap")
	var pending domain.Page[domain.Decision]
	consoleREST(t, f, "/api/v1/me/pending-decisions", &pending)
	if len(pending.Items) != 1 {
		t.Fatalf("same scoped gap reported by two members produced %d open decisions, want 1", len(pending.Items))
	}
	visible := pending.Items[0]
	if visible.ID != first.ID || second.ID != first.ID || visible.Version != first.Version || visible.Scope != firstRun.Scope ||
		visible.OwnerMemberID != firstRun.MemberID || visible.AuthorMemberID != firstRun.MemberID || visible.AuthorTurnID != firstRun.TurnID ||
		visible.SourceMessageID != first.SourceMessageID || second.OwnerMemberID != firstRun.MemberID {
		t.Fatal("the second report changed the original decision, source or routing owner")
	}
	draft, err := f.s.CreateTask(f.ctx, firstRun.Scope, domain.TaskInput{Title: "周末样本验证", Acceptance: "核对样本"}, key("sample draft"))
	if err != nil {
		t.Fatal(err)
	}
	firstAuth := consoleQuestion(t, f, firstRun, draft.ID, "需要读取样本", "first authorization")
	secondAuth := consoleQuestion(t, f, secondRun, draft.ID, "需要读取样本", "second authorization")
	if firstAuth.ID == secondAuth.ID || firstAuth.TaskID != draft.ID || secondAuth.TaskID != draft.ID ||
		firstAuth.OwnerMemberID != firstRun.MemberID || secondAuth.OwnerMemberID != secondRun.MemberID ||
		firstAuth.Kind != domain.AuthorizationDecision || secondAuth.Kind != domain.AuthorizationDecision {
		t.Fatal("authorization proposals must keep their original owner and task")
	}
	other, err := f.s.CallMemberTool(f.ctx, secondRun, domain.MemberCall{Name: domain.ToolProposeTaskDecision,
		PayloadSHA256: key("different sample gap").PayloadSHA256, Input: domain.ToolProposeDecisionInput{
			ToolWrite: domain.ToolWrite{IdempotencyKey: "different sample gap"}, Question: "是否调整告警阈值？", Facts: "已核对工作日"}})
	if err != nil {
		t.Fatal(err)
	}
	if other.(domain.Decision).ID == first.ID {
		t.Fatal("unrelated questions in the same scope must keep separate decisions")
	}
	events := consoleEvents(t, f, firstRun.Scope)
	answer, err := f.s.AnswerDecision(f.ctx, visible.ID, domain.AnswerInput{Version: visible.Version, Text: "只看工作日"}, key("answer sample gap"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		message, err := r.Message(firstRun.Scope, answer.AnswerMessageID)
		if err != nil {
			return err
		}
		if message.ReplyToMessageID != first.SourceMessageID {
			t.Fatalf("answer replied to %v, want original source %v", message.ReplyToMessageID, first.SourceMessageID)
		}
		deliveries := 0
		for _, event := range drainConsoleEvents(events) {
			if event.Type != domain.EventDelivery {
				continue
			}
			delivery, err := r.Delivery(firstRun.Scope, event.EntityID)
			if err != nil {
				return err
			}
			if delivery.MessageID == answer.AnswerMessageID {
				deliveries++
				if delivery.RecipientMemberID != firstRun.MemberID {
					t.Errorf("answer routed to %v, want original owner %v", delivery.RecipientMemberID, firstRun.MemberID)
				}
			}
		}
		if deliveries != 1 {
			t.Errorf("answer produced %d deliveries, want 1", deliveries)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestConsoleQuestionsStaySeparateAcrossScopes(t *testing.T) {
	f := newFixture(t)
	one := f.member(t, "第一话题成员", domain.Permanent)
	two := f.member(t, "第二话题成员", domain.Permanent)
	oneScope := f.fixtureTopic(t, "告警验证 GAP-101", "first gap scope")
	twoScope := f.fixtureTopic(t, "告警验证 GAP-102", "second gap scope")
	oneTopic := f.message(t, domain.MessageInput{ThreadID: oneScope.ThreadID, Content: "告警验证 GAP-101", Routing: domain.RouteDirect,
		RecipientMemberIDs: []domain.ID{one.ID}}, key("first gap topic"))
	twoTopic := f.message(t, domain.MessageInput{ThreadID: twoScope.ThreadID, Content: "告警验证 GAP-102", Routing: domain.RouteDirect,
		RecipientMemberIDs: []domain.ID{two.ID}}, key("second gap topic"))
	if oneTopic.Message.ThreadID == twoTopic.Message.ThreadID {
		t.Fatal("expected distinct topics")
	}
	startConsoleProvider(t, f)
	firstRun, secondRun := nextConsoleRun(t, f), nextConsoleRun(t, f)
	first := consoleQuestion(t, f, firstRun, "", "已核对工作日", "first topic question")
	second := consoleQuestion(t, f, secondRun, "", "已核对工作日", "second topic question")
	if first.ID == second.ID || first.Scope == second.Scope || first.OwnerMemberID != firstRun.MemberID || second.OwnerMemberID != secondRun.MemberID {
		t.Fatal("identical questions from distinct topics must keep their own scope and owner")
	}
}

func TestConsoleCorrectionWithdrawsPendingAuthorization(t *testing.T) {
	f := newFixture(t)
	worker := f.member(t, "执行成员", domain.Permanent)
	grant := writeGrant(t, f, worker.ID, "correction grant")
	request := func(issue string) domain.MessageResult {
		scope := f.fixtureTopic(t, issue, issue)
		return f.routedMessage(t, domain.MessageInput{ThreadID: scope.ThreadID, Content: "请修改文件 " + issue + "。",
			RecipientMemberIDs: []domain.ID{worker.ID}}, key(issue), policyDirectoryProposal(grant, routeproposal.WorkspaceWrite))
	}
	first, other := request("GAP-201"), request("GAP-202")
	if first.Decision == nil || other.Decision == nil || first.Message.ThreadID == other.Message.ThreadID {
		t.Fatal("expected two scoped authorization requests")
	}
	var pending domain.Page[domain.Decision]
	consoleREST(t, f, "/api/v1/me/pending-decisions", &pending)
	if len(pending.Items) != 2 {
		t.Fatalf("expected both authorizations before correction, got %d", len(pending.Items))
	}
	events := consoleEvents(t, f, first.Message.Scope)
	_, err := f.s.CorrectThread(f.ctx, f.scope, domain.ThreadCorrectionInput{MessageID: first.Message.ID,
		ThreadID: other.Message.ThreadID}, key("move authorization source"))
	if err != nil {
		t.Fatal(err)
	}
	consoleREST(t, f, "/api/v1/me/pending-decisions?limit=1", &pending)
	if len(pending.Items) != 1 || pending.Items[0].ID != other.Decision.ID || pending.NextCursor != "" {
		t.Fatalf("inbox should contain only the authorization with a current source, got %d items and cursor %q", len(pending.Items), pending.NextCursor)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		withdrawn, err := r.Decision(first.Decision.ID)
		if err == nil && (withdrawn.Status != domain.DecisionWithdrawn || withdrawn.WithdrawnAt == nil ||
			withdrawn.SourceMessageID != first.Message.ID || withdrawn.AnswerID != "") {
			t.Fatalf("corrected authorization lost its source or still has status %q", withdrawn.Status)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if updates := countConsoleDecisionEvents(events, first.Decision.ID); updates != 1 {
		t.Fatalf("correction published %d decision updates to the original topic, want 1", updates)
	}
	choice := 0
	_, err = f.s.AnswerDecision(f.ctx, first.Decision.ID, domain.AnswerInput{Version: first.Decision.Version, OptionIndex: &choice}, key("answer corrected authorization"))
	if !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("answer to corrected authorization returned %v, want precondition failure", err)
	}
	if _, err := f.s.CorrectThread(f.ctx, f.scope, domain.ThreadCorrectionInput{MessageID: first.Message.ID,
		ThreadID: first.Message.ThreadID}, key("return authorization source")); err != nil {
		t.Fatal(err)
	}
	consoleREST(t, f, "/api/v1/me/pending-decisions", &pending)
	if len(pending.Items) != 1 || pending.Items[0].ID != other.Decision.ID {
		t.Fatal("moving the source back must not reopen a withdrawn authorization")
	}
}

func TestConsolePreviouslyCorrectedPolicyReplyIsAbsentFromPending(t *testing.T) {
	f := newFixture(t)
	worker := f.member(t, "执行成员", domain.Permanent)
	grant := writeGrant(t, f, worker.ID, "policy reply grant")
	first := f.routedMessage(t, domain.MessageInput{Content: "请修改文件 GAP-301。", RecipientMemberIDs: []domain.ID{worker.ID}},
		key("original policy request"), policyDirectoryProposal(grant, routeproposal.WorkspaceWrite))
	other := f.publicTopicMessage(t, "新话题：后续工作", "后续工作", "policy reply destination")
	if first.Decision == nil || first.Message.ThreadID == other.Message.ThreadID {
		t.Fatal("expected an authorization request and another topic")
	}
	decision := *first.Decision
	decision.ID, decision.SourceMessageID = "reply-authorization", "policy-reply"
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		_, err := tx.InsertMessage(domain.Message{ID: decision.SourceMessageID, Scope: first.Message.Scope,
			SenderID: domain.LocalUser, SourceKind: domain.SourcePolicy, ReplyToMessageID: first.Message.ID,
			Content: "确认这个请求", CreatedAt: time.Now().UTC()})
		if err != nil {
			return err
		}
		if err := tx.SaveDecision(decision); err != nil {
			return err
		}
		_, err = tx.InsertCorrection(domain.ThreadCorrection{ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID,
			ThreadCorrectionInput: domain.ThreadCorrectionInput{MessageID: first.Message.ID, ThreadID: other.Message.ThreadID},
			CreatedAt:             other.Message.CreatedAt}, other.Message.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	choice := 0
	_, err := f.s.AnswerDecision(f.ctx, decision.ID, domain.AnswerInput{Version: decision.Version, OptionIndex: &choice}, key("answer old policy reply"))
	if !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("answer to authorization quoting a moved request returned %v", err)
	}
	var pending domain.Page[domain.Decision]
	consoleREST(t, f, "/api/v1/me/pending-decisions", &pending)
	if len(pending.Items) != 0 {
		t.Fatalf("inbox included %d authorizations with previously moved sources, want 0", len(pending.Items))
	}
}

func TestConsoleManualReviewClosesOnlyItsSubmissionDecision(t *testing.T) {
	for _, outcome := range []domain.ReviewOutcome{domain.ReviewAccepted, domain.ReviewRejected} {
		t.Run(string(outcome), func(t *testing.T) {
			f, task, sub := submitForVerification(t, false, false)
			scope := f.scope
			scope.ThreadID = task.ThreadID
			other := f.routedMessage(t, domain.MessageInput{ThreadID: scope.ThreadID, Content: "请写一份独立的规划记录。"},
				key("unrelated review decision"), fixtureRouteSpec{Intent: routeproposal.RequestWork})
			pending, err := f.s.PendingDecisions(f.ctx, scope, domain.PageQuery{})
			if err != nil || other.Decision == nil || len(pending.Items) != 2 {
				t.Fatalf("expected submission and unrelated decisions: %d %v", len(pending.Items), err)
			}
			var decision domain.Decision
			for _, d := range pending.Items {
				if d.Question.SubmissionID == sub.ID && d.Question.Action == domain.ReviewSubmission {
					decision = d
				}
			}
			if decision.ID == "" {
				t.Fatal("missing pending submission review")
			}
			events := consoleEvents(t, f, scope)
			in := domain.ReviewInput{SubmissionID: sub.ID, Outcome: outcome, Reason: "本次终审核对"}
			review, err := f.s.Review(f.ctx, scope, task.ID, in, key("manual review"))
			if err != nil {
				t.Fatal(err)
			}
			reviews, err := f.s.Reviews(f.ctx, scope, task.ID, domain.PageQuery{})
			if err != nil || len(reviews.Items) != 1 || reviews.Items[0].ID != review.ID || review.ReviewInput != in || review.ReviewedBy != domain.LocalUser {
				t.Fatalf("unexpected review receipt: %+v %v", reviews, err)
			}
			pending, err = f.s.PendingDecisions(f.ctx, scope, domain.PageQuery{})
			if err != nil || len(pending.Items) != 1 || pending.Items[0].ID != other.Decision.ID {
				t.Fatalf("manual review should close only the submission decision: %+v %v", pending, err)
			}
			if err := f.db.View(f.ctx, func(r domain.Reader) error {
				withdrawn, err := r.Decision(decision.ID)
				if err == nil && (withdrawn.Status != domain.DecisionWithdrawn || withdrawn.WithdrawnAt == nil ||
					withdrawn.SourceMessageID != decision.SourceMessageID || withdrawn.AnswerID != "") {
					t.Fatalf("manual review did not withdraw its decision with source intact: %+v", withdrawn)
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if updates := countConsoleDecisionEvents(events, task.ID); updates != 1 {
				t.Fatalf("manual review published %d automatic decision updates for the task, want 1", updates)
			}
			if _, err = f.s.AnswerDecision(f.ctx, decision.ID, domain.AnswerInput{Version: decision.Version, Review: &in}, key("answer closed review")); !errors.Is(err, domain.PreconditionFailed) {
				t.Fatalf("answer to the reviewed submission returned %v, want precondition failure", err)
			}
		})
	}
}

type unavailableInboxReads struct{ domain.Store }

func (s unavailableInboxReads) Update(ctx context.Context, fn func(domain.Transaction) error) error {
	return s.Store.Update(ctx, func(tx domain.Transaction) error {
		return fn(unavailableInboxTx{tx})
	})
}

type unavailableInboxTx struct{ domain.Transaction }

func (unavailableInboxTx) PendingDecisions(domain.Scope, domain.PageQuery) (domain.Page[domain.Decision], error) {
	return domain.Page[domain.Decision]{}, domain.Unavailable
}

func TestConsoleManualReviewDoesNotDependOnInboxPage(t *testing.T) {
	f, task, sub := submitForVerification(t, false, false)
	s, err := platform.New(platform.Config{DataDir: t.TempDir()}, unavailableInboxReads{f.db}, f.p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	in := domain.ReviewInput{SubmissionID: sub.ID, Outcome: domain.ReviewAccepted}
	out, err := s.Review(f.ctx, f.scope, task.ID, in, key("review when inbox page is unavailable"))
	if err != nil || out.ID == "" {
		t.Fatalf("manual review should persist with an unavailable inbox page, got %v", err)
	}
}

func consoleEvents(t *testing.T, f fixture, scope domain.Scope) <-chan domain.Event {
	t.Helper()
	ctx, cancel := context.WithCancel(f.ctx)
	t.Cleanup(cancel)
	events, err := f.s.Events().Subscribe(ctx, scope, "")
	if err != nil {
		t.Fatal(err)
	}
	return events
}

func drainConsoleEvents(events <-chan domain.Event) []domain.Event {
	var out []domain.Event
	for {
		select {
		case event, ok := <-events:
			if !ok {
				return out
			}
			out = append(out, event)
		default:
			return out
		}
	}
}

func countConsoleDecisionEvents(events <-chan domain.Event, entityID domain.ID) int {
	count := 0
	for _, event := range drainConsoleEvents(events) {
		if event.Type == domain.EventDecision && event.EntityID == entityID {
			count++
		}
	}
	return count
}

func TestConsoleAnswerReceiptSurvivesRefreshWithoutReenteringPending(t *testing.T) {
	f := newFixture(t)
	identity := startConsoleRun(t, f)
	q := consoleQuestion(t, f, identity, "", "仅核对了工作日", "receipt question")
	answer, err := f.s.AnswerDecision(f.ctx, q.ID, domain.AnswerInput{Version: q.Version, Text: "这次只看工作日"}, key("receipt answer"))
	if err != nil {
		t.Fatal(err)
	}
	var pending, receipts domain.Page[domain.Decision]
	consoleREST(t, f, "/api/v1/me/pending-decisions", &pending)
	consoleREST(t, f, "/api/v1/me/pending-decisions?status=answered", &receipts)
	if len(pending.Items) != 0 || len(receipts.Items) != 1 || receipts.Items[0].ID != q.ID || receipts.Items[0].Status != domain.DecisionAnswered ||
		receipts.Items[0].AnswerMessageID == "" || receipts.Items[0].AnswerMessageID != answer.AnswerMessageID ||
		receipts.Items[0].AnswerText != "这次只看工作日" || receipts.Items[0].AnsweredAt == nil {
		t.Fatal("已答回执应与原事项、原频道答复和确认时间关联")
	}
	other, err := f.s.CreateChannel(f.ctx, f.scope.ProjectID, domain.ChannelInput{Name: "另一群"}, key("receipt other channel"))
	if err != nil {
		t.Fatal(err)
	}
	consoleREST(t, f, "/api/v1/me/pending-decisions?status=answered&project_id="+string(f.scope.ProjectID)+"&channel_id="+string(other.ID), &receipts)
	if len(receipts.Items) != 0 {
		t.Fatal("其他频道不能查看该回执")
	}
}

func TestConsoleCancelledTaskWithdrawsItsPendingDecision(t *testing.T) {
	f := newFixture(t)
	identity := startConsoleRun(t, f)
	task, err := f.s.CreateTask(f.ctx, identity.Scope, domain.TaskInput{Title: "待授权任务", Acceptance: "交付记录"}, key("console task"))
	if err != nil {
		t.Fatal(err)
	}
	q := consoleQuestion(t, f, identity, task.ID, "", "task question")
	other := consoleQuestion(t, f, identity, "", "另一项讨论", "unrelated question")
	if _, err := f.s.CancelTask(f.ctx, identity.Scope, task.ID, "不再需要", key("console cancel task")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.AnswerDecision(f.ctx, q.ID, domain.AnswerInput{Version: q.Version, Text: "授权本次"}, key("stale task decision")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("stale answer returned %v", err)
	}
	pending, err := f.s.PendingDecisions(f.ctx, identity.Scope, domain.PageQuery{})
	if err != nil || len(pending.Items) != 1 || pending.Items[0].ID != other.ID {
		t.Fatal("取消任务应移除原待决，同时保留同话题的无关事项")
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		stale, err := r.Decision(q.ID)
		if err == nil && (stale.Status != domain.DecisionWithdrawn || stale.WithdrawnAt == nil || stale.SourceMessageID != q.SourceMessageID || stale.AnswerID != "") {
			t.Fatal("失效待决应持久标记撤回并保留来源")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestConsoleMemberExitWithdrawsItsUnansweredQuestion(t *testing.T) {
	f := newFixture(t)
	identity := startConsoleRun(t, f)
	q := consoleQuestion(t, f, identity, "", "成员需继续跟进", "member exit question")
	if _, err := f.s.LeaveMember(f.ctx, f.scope, identity.MemberID, key("console leave")); err != nil {
		t.Fatal(err)
	}
	pending, err := f.s.PendingDecisions(f.ctx, identity.Scope, domain.PageQuery{})
	if err != nil || len(pending.Items) != 0 {
		t.Error("成员退出后，其待续办问题应从待处理移除")
	}
	if _, err := f.s.AnswerDecision(f.ctx, q.ID, domain.AnswerInput{Version: q.Version, Text: "继续跟进"}, key("answer departed")); !errors.Is(err, domain.PreconditionFailed) {
		t.Errorf("answer to a departed member returned %v", err)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		stale, err := r.Decision(q.ID)
		if err == nil && (stale.Status != domain.DecisionWithdrawn || stale.WithdrawnAt == nil || stale.AnswerID != "") {
			t.Fatal("退出成员的待决应持久标记撤回")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
