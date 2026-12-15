package platform_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestWaitingReplySteps(t *testing.T) {
	f := newFixture(t)
	api := libraryAPI(t, f)
	first := f.member(t, "核对成员", domain.Permanent)
	second := f.member(t, "导出成员", domain.Permanent)
	next, finish := waitingStepRuns(t, f, 1)
	want := make(map[domain.ID]domain.ID)
	for _, tc := range []struct {
		member          domain.Member
		question, reply string
	}{
		{first, "是否包含周末？", "已读取数据，等待你的选择。"},
		{second, "要导出所有列吗？", ""},
	} {
		f.message(t, domain.MessageInput{RecipientMemberIDs: []domain.ID{tc.member.ID}, Content: "请读取样本。"}, key(tc.member.Name))
		req := next()
		d, err := policyMCP[domain.Decision](t, api, req.MCPToken, domain.ToolProposeTaskDecision, domain.ToolProposeDecisionInput{
			ToolWrite: domain.ToolWrite{IdempotencyKey: "ask"}, Question: tc.question})
		if err != nil {
			t.Fatal(err)
		}
		finish <- tc.reply
		awaitWorkspaceMCPWriteState(t, f, d.AuthorTurnID, domain.RunSucceeded)
		run, err := f.s.AgentRun(f.ctx, d.AuthorTurnID)
		if err != nil || run.Receipt == nil || len(run.Receipt.Tools) != 1 {
			t.Fatalf("缺少公开工具步骤 %v", err)
		}
		source := d.SourceMessageID
		if tc.reply != "" {
			source = run.ReplyMessageID
		}
		want[source] = d.AuthorTurnID
	}
	var messages domain.Page[domain.Message]
	consoleREST(t, f, channelAPI(f.scope)+"/messages", &messages)
	for _, m := range messages.Items {
		if m.ReplySteps != nil {
			if want[m.ID] != m.ReplySteps.TurnID || m.ReplySteps.Count != 1 {
				t.Fatalf("步骤错配到消息 %q", m.Content)
			}
			delete(want, m.ID)
		}
	}
	if len(want) != 0 {
		t.Fatalf("待答轮次的工具步骤丢失 %v", want)
	}
	verifyChangesBrowser(t, f.s, "waiting-steps")
}

func TestWaitingTaskSteps(t *testing.T) {
	f := newFixture(t)
	api := libraryAPI(t, f)
	scope, task, grant := ordinaryChatWriteTask(t, f, api)
	next, finish := waitingStepRuns(t, f, 13)
	req := next()
	question, err := policyMCP[domain.Decision](t, api, req.MCPToken, domain.ToolProposeTaskDecision, domain.ToolProposeDecisionInput{
		ToolWrite: domain.ToolWrite{IdempotencyKey: "question"}, TaskID: task.ID, Question: "需要兼容旧格式吗？"})
	if err != nil {
		t.Fatal(err)
	}
	finish <- "已核对配置。"
	awaitWorkspaceMCPWriteState(t, f, question.AuthorTurnID, domain.RunSucceeded)
	run, err := f.s.AgentRun(f.ctx, question.AuthorTurnID)
	if err != nil || run.ReplyMessageID == "" || run.Receipt == nil || len(run.Receipt.Tools) != 13 {
		t.Fatalf("缺少正式答复或实际工具记录 %v", err)
	}
	read := func() *domain.ReplySteps {
		t.Helper()
		path := channelAPI(scope) + "/history?message_id=" + string(run.ReplyMessageID)
		res := libraryRequest(t, api, "GET", path, "", "", nil)
		if strings.Contains(res.Body.String(), "private-") {
			t.Fatal("内联步骤包含私有调用标识或参数")
		}
		page := libraryResponse[domain.Page[domain.Message]](t, res, 200)
		if len(page.Items) != 1 || page.Items[0].ID != run.ReplyMessageID {
			t.Fatal("未定位到本轮答复")
		}
		return page.Items[0].ReplySteps
	}
	steps := read()
	if steps == nil || steps.TurnID != question.AuthorTurnID || steps.TaskID != task.ID || steps.Count != 13 || len(steps.Tools) != 12 ||
		steps.Tools[0].Index != 2 || steps.Tools[11].Index != 13 {
		t.Fatalf("待答步骤预览错配 %+v", steps)
	}
	if _, err := f.s.RevokeGrant(f.ctx, scope, grant.ID, key("revoke")); err != nil {
		t.Fatal(err)
	}
	if read() != nil {
		t.Fatal("撤权后不应再提供步骤")
	}
}

func waitingStepRuns(t *testing.T, f fixture, count int) (func() domain.RunRequest, chan<- string) {
	t.Helper()
	ready := make(chan domain.RunRequest)
	finish := make(chan string)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		start := time.Now().UTC()
		out := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &start}
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &start}); err != nil {
			return out, err
		}
		id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return out, err
		}
		run, err := f.s.AgentRun(ctx, id.TurnID)
		if err != nil {
			return out, err
		}
		if run.Trigger.SourceKind == domain.SourcePolicy && run.Trigger.ReplyToMessageID != "" {
			out.Text = "收到答复，继续导出。"
			return out, nil
		}
		for i := range count {
			tool := domain.ProviderToolActivity{Key: fmt.Sprintf("private-key-%d", i), Kind: domain.LiveRead, State: domain.LiveToolSucceeded,
				LiveToolDetails: domain.LiveToolDetails{Name: "读取样本", Summary: "private-argument.csv"}}
			if err := emit(domain.ProviderEvent{Activity: &domain.ProviderActivity{Phase: domain.LiveWorking, Tool: &tool}}); err != nil {
				return out, err
			}
		}
		select {
		case ready <- req:
		case <-ctx.Done():
			return out, ctx.Err()
		}
		select {
		case out.Text = <-finish:
		case <-ctx.Done():
			return out, ctx.Err()
		}
		at := time.Now().UTC()
		out.FinishedAt = &at
		return out, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	return func() domain.RunRequest {
		t.Helper()
		select {
		case req := <-ready:
			return req
		case <-time.After(5 * time.Second):
			t.Fatal("未进入提问步骤")
			return domain.RunRequest{}
		}
	}, finish
}
