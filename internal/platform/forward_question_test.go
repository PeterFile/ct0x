package platform_test

import (
	"strings"
	"testing"

	"agentworkspace/internal/coordination"
	"agentworkspace/internal/domain"
)

func TestForwardQuestionPublishesOnlyTheRequestedAnswer(t *testing.T) {
	f := newFixture(t)
	api := libraryAPI(t, f)
	lead := f.member(t, "天然", domain.Permanent)
	peer := f.member(t, "科技", domain.Permanent)
	setChatDefault(t, f, lead.ID, "lead")
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	const text = "这两个名字里，我想听听科技本人的选择。"
	source := f.message(t, domain.MessageInput{Content: text}, key("topic")).Message
	run := takeBudgetedDiscussionRuns(t, ready, f.scope, lead)[lead.ID]
	in := map[string]any{"idempotency_key": "forward", "forward_question": true, "content": "", "recipient_member_ids": []domain.ID{peer.ID}}
	sent, err := policyMCP[domain.MessageResult](t, api, run.request.MCPToken, domain.ToolSendMessage, in)
	if err != nil {
		t.Fatal(err)
	}
	if sent.Message.ID != source.ID || sent.Message.Content != text || len(sent.Deliveries) != 1 || sent.Deliveries[0].MessageID != source.ID || sent.Deliveries[0].RecipientMemberID != peer.ID {
		t.Fatalf("转交未绑定原问题和指定成员 %+v", sent)
	}
	retry, err := policyMCP[domain.MessageResult](t, api, run.request.MCPToken, domain.ToolSendMessage, in)
	if err != nil || len(retry.Deliveries) != 1 || retry.Deliveries[0].ID != sent.Deliveries[0].ID {
		t.Fatalf("重试未返回原投递 %v", err)
	}
	if !strings.Contains(run.request.SystemPrompt, "forward_question=true") {
		t.Fatal("未向接话人说明静默投递")
	}
	if _, err := budgetedDiscussionPost(f, run.id, "post", "已送达"); err == nil {
		t.Fatal("转交后又发了一条消息")
	}
	const recap = "我已经把问题定向转给科技了。"
	bus := f.s.Events().(*coordination.Events)
	bus.PublishLiveActivity(f.scope, run.id.TurnID, lead.ID, domain.ProviderActivity{Phase: domain.LiveResponding, Text: recap})
	for _, frame := range bus.LiveActivityFrames(f.scope, nil) {
		if frame.TurnID == run.id.TurnID && frame.Text != "" {
			t.Fatalf("转述出现在实时消息 %q", frame.Text)
		}
	}
	run.finish <- recap
	recipient := takeBudgetedDiscussionRuns(t, ready, f.scope, peer)[peer.ID]
	if !strings.Contains(recipient.request.Prompt, text) || strings.Contains(recipient.request.Prompt, recap) {
		t.Fatal("目标未收到用户原话或收到了转述")
	}
	recipient.finish <- "我选页间。"
	first := waitForContextRun(t, f, f.scope, lead.ID, source.ID)
	if first.Reply != nil || first.ReplyMessageID != "" || first.Receipt == nil || first.Receipt.Text != "" {
		t.Fatal("将原话或转述误记为接话人答复")
	}
	answer := waitForContextRun(t, f, f.scope, peer.ID, source.ID)
	if answer.Reply == nil || answer.Reply.ReplyToMessageID != source.ID || answer.Reply.QuoteExcerpt != text {
		t.Fatal("没有引用用户原话")
	}
	history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
	if err != nil || len(history.Items) != 2 || history.Items[0].ID != answer.ReplyMessageID || history.Items[1].ID != source.ID {
		t.Fatalf("出现额外发言 %+v %v", history, err)
	}
}
