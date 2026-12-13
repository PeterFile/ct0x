package platform_test

import (
	"net/http"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func answerFor(t *testing.T, api *http.Server, scope domain.Scope, id domain.ID) domain.Decision {
	t.Helper()
	page := libraryResponse[domain.Page[domain.Decision]](t, libraryRequest(t, api, http.MethodGet,
		scopedDecisionList(scope)+"&status=answered", "", "", nil), http.StatusOK)
	for _, d := range page.Items {
		if d.ID == id {
			return d
		}
	}
	t.Fatalf("未查到答复 %s", id)
	return domain.Decision{}
}

func TestAnswerProgressFollowsOnlyTheClaimedAnswer(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	question := consoleQuestion(t, f.fixture, owner.identity, f.task.ID, "周末样本需另行查询", "progress-question")
	answer, err := f.s.AnswerDecision(f.ctx, question.ID, domain.AnswerInput{Version: question.Version, Text: "只看工作日"}, key("progress-answer"))
	if err != nil || answer.AnswerProgress != domain.AnswerSaved || answer.AnswerMessageID == "" {
		t.Fatalf("答复未保存 %v, %v", answer.AnswerProgress, err)
	}
	read := func() domain.AnswerProgress {
		return answerFor(t, f.server, f.scope, question.ID).AnswerProgress
	}
	f.message(t, domain.MessageInput{Content: "并行讨论", RecipientMemberIDs: []domain.ID{f.owner.ID}}, key("parallel-chat"))
	other := f.next(t)
	if other.identity.TaskID != "" || other.identity.MemberID != owner.identity.MemberID {
		t.Fatal("没有收到同一成员的并行聊天")
	}
	close(other.release)
	waitFor(t, func() bool {
		turn, err := f.s.AgentRun(f.ctx, other.identity.TurnID)
		return err == nil && turn.State == domain.RunSucceeded
	})
	if got := read(); got != domain.AnswerSaved {
		t.Fatalf("同一成员的其他运行不应推进回执，得到 %s", got)
	}
	close(owner.release)
	continuing := f.next(t)
	if continuing.identity.TaskID != f.task.ID || read() != domain.AnswerReceived {
		t.Fatal("只有接收凭据时不能宣称已恢复")
	}
	call := domain.MemberCall{Name: domain.ToolSendMessage, PayloadSHA256: key("progress-note").PayloadSHA256,
		Input: domain.ToolSendMessageInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "progress-note"}, Content: "已接着核对工作日样本"}}
	if _, err = f.s.CallMemberTool(f.ctx, continuing.identity, call); err != nil {
		t.Fatal(err)
	}
	if got := read(); got != domain.AnswerResumed {
		t.Fatalf("本轮实际发言后应显示已恢复，得到 %s", got)
	}
	close(continuing.release)
	waitFor(t, func() bool {
		turn, err := f.s.AgentRun(f.ctx, continuing.identity.TurnID)
		return err == nil && turn.State == domain.RunSucceeded
	})
	reopened := answerFor(t, reopenDecisionREST(t, f.fixture), f.scope, question.ID)
	if reopened.AnswerProgress != domain.AnswerResumed || reopened.AnswerID != answer.AnswerID {
		t.Fatalf("重开后回执错误，得到 %s", reopened.AnswerProgress)
	}
}

func TestAnswerProgressSeparatesOriginalAuthorizationAndHandover(t *testing.T) {
	f := newFixture(t)
	first := f.member(t, "原成员", domain.Temporary)
	other := f.member(t, "新成员", domain.Permanent)
	request := f.routedMessage(t, domain.MessageInput{Content: "请写一份报告"}, key("request"),
		fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: "写一份报告", SpeakerNames: []string{first.Name}})
	if request.Decision == nil {
		t.Fatal("缺少授权请求")
	}
	index := 0
	approved, err := f.s.AnswerDecision(f.ctx, request.Decision.ID, domain.AnswerInput{Version: request.Decision.Version, OptionIndex: &index}, key("approve"))
	if err != nil || approved.AnswerProgress != domain.AnswerSaved {
		t.Fatalf("仅授权未开工，得到 %s，%v", approved.AnswerProgress, err)
	}
	if _, err = f.s.LeaveMember(f.ctx, f.scope, first.ID, key("leave")); err != nil {
		t.Fatal(err)
	}
	pending, err := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(pending.Items) != 1 || pending.Items[0].Kind != domain.HandoverDecision {
		t.Fatalf("缺少交接决定 %v", err)
	}
	change := pending.Items[0]
	handover, err := f.s.AnswerDecision(f.ctx, change.ID, domain.AnswerInput{Version: change.Version, MemberID: other.ID}, key("transfer"))
	if err != nil || handover.AnswerProgress != domain.AnswerSaved {
		t.Fatalf("仅交接未启动，得到 %s，%v", handover.AnswerProgress, err)
	}
	if err = f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	waitProviderRun(t, f, other.ID, domain.RunSucceeded)
	api := libraryAPI(t, f)
	if got := answerFor(t, api, f.scope, change.ID).AnswerProgress; got != domain.AnswerResumed {
		t.Fatalf("交接后接手成员已执行，得到 %s", got)
	}
	if got := answerFor(t, api, f.scope, approved.ID).AnswerProgress; got != domain.AnswerSaved {
		t.Fatalf("新成员的回执不能用于原分派，得到 %s", got)
	}
}

func TestAnswerProgressAuthorizationFollowsInitialWork(t *testing.T) {
	f := collaborationSetup(t, false)
	run := f.next(t)
	read := func() domain.AnswerProgress {
		page, err := f.s.DecisionReceipts(f.ctx, f.scope, domain.PageQuery{})
		if err != nil || len(page.Items) != 1 || page.Items[0].Kind != domain.AuthorizationDecision {
			t.Fatalf("缺少授权回执 %v", err)
		}
		return page.Items[0].AnswerProgress
	}
	if got := read(); got != domain.AnswerReceived {
		t.Fatalf("批准后由运行器接收，得到 %s", got)
	}
	close(run.release)
	waitFor(t, func() bool { return read() == domain.AnswerResumed })
}

func TestAnswerProgressFailureAloneDoesNotProveResumption(t *testing.T) {
	f := collaborationSetup(t, false)
	run := f.next(t)
	run.outcome <- domain.RunFailed
	waitFor(t, func() bool {
		turn, err := f.s.AgentRun(f.ctx, run.identity.TurnID)
		return err == nil && turn.State == domain.RunFailed
	})
	page, err := f.s.DecisionReceipts(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(page.Items) != 1 || page.Items[0].AnswerProgress != domain.AnswerReceived {
		t.Fatalf("已接收后直接失败，缺少继续工作凭据，得到 %+v，%v", page.Items, err)
	}
}

func TestAnswerProgressTracksEachNativeReplyInOneTurn(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	ask := func(id string) (domain.NativePrompt, domain.Decision) {
		t.Helper()
		input := nativeInput(t, f, owner)
		input.Key = id
		prompt, d := nativePrompt(t, f, owner, input)
		t.Cleanup(prompt.Close)
		receipt, err := f.s.AnswerDecision(f.ctx, d.ID, domain.AnswerInput{
			Version: d.Version, Text: "只看工作日", ChatSource: &domain.ChatAnswerSource{Scope: d.Scope, MessageID: d.SourceMessageID},
		}, key(id))
		if err != nil || receipt.AnswerProgress != domain.AnswerSaved {
			t.Fatalf("原轮答复未保存 %s，%v", receipt.AnswerProgress, err)
		}
		awaitNative(t, prompt)
		if answer, err := prompt.Claim(f.ctx); err != nil || answer.Text != receipt.AnswerText {
			t.Fatalf("同轮答复与原文不符 %v", err)
		}
		noNativeWake(t, f, receipt)
		return prompt, receipt
	}
	first, a := ask("first-native-question")
	second, b := ask("second-native-question")
	check := func(api *http.Server, want domain.AnswerProgress) {
		t.Helper()
		x, y := answerFor(t, api, f.scope, a.ID), answerFor(t, api, f.scope, b.ID)
		if x.AnswerProgress != want || y.AnswerProgress != domain.AnswerSaved || y.NativeReplyState != domain.NativeSending {
			t.Fatalf("同轮答复回执不符，第一条应为 %s，实际 %s、%s", want, x.AnswerProgress, y.AnswerProgress)
		}
	}
	check(f.server, domain.AnswerSaved)
	if err := first.Record(f.ctx, domain.NativeReceived); err != nil {
		t.Fatal(err)
	}
	check(f.server, domain.AnswerReceived)
	if err := first.Record(f.ctx, domain.NativeResumed); err != nil {
		t.Fatal(err)
	}
	check(f.server, domain.AnswerResumed)
	first.Close()
	second.Close()
	close(owner.release)
	waitFor(t, func() bool {
		run, err := f.s.AgentRun(f.ctx, owner.identity.TurnID)
		return err == nil && run.State == domain.RunSucceeded
	})
	check(reopenDecisionREST(t, f.fixture), domain.AnswerResumed)
}
