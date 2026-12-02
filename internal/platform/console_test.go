package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
)

func startConsoleRun(t *testing.T, f fixture) domain.ExecutionIdentity {
	t.Helper()
	member := f.member(t, "调查成员", domain.Permanent)
	f.message(t, domain.MessageInput{Content: "看看当前情况", RecipientMemberIDs: []domain.ID{member.ID}}, key("console trigger"))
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
