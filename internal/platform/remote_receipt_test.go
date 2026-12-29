package platform_test

import (
	"encoding/json"
	"errors"
	"testing"

	"agentworkspace/internal/domain"
)

func TestReceiptOnlyReadsCompletedWrites(t *testing.T) {
	f := newFixture(t)
	m := key("message")
	q := domain.ReceiptQuery{Operation: "send_message", Scope: f.scope}
	if raw, err := f.s.ReadReceipt(f.ctx, q, m); !errors.Is(err, domain.NotFound) || len(raw) != 0 {
		t.Fatalf("缺失请求不应有回执: %v", err)
	}
	sent := f.message(t, domain.MessageInput{Content: "请保留原消息"}, m)
	f = restartDirectFixture(t, f)
	for range 2 {
		raw, err := f.s.ReadReceipt(f.ctx, q, m)
		var result domain.MessageResult
		if err != nil || json.Unmarshal(raw, &result) != nil || result.Message.ID != sent.Message.ID || result.Message.Content != sent.Message.Content {
			t.Fatalf("未找到原发言: %v", err)
		}
	}
	changed := m
	changed.PayloadSHA256 = key("other-device-or-body").PayloadSHA256
	if _, err := f.s.ReadReceipt(f.ctx, q, changed); !errors.Is(err, domain.Conflict) {
		t.Fatalf("没有拒绝摘要冲突: %v", err)
	}
	other := q
	other.ChannelID = "other"
	if _, err := f.s.ReadReceipt(f.ctx, other, m); !errors.Is(err, domain.NotFound) {
		t.Fatalf("跨频道取得回执: %v", err)
	}
	other = q
	other.Operation = "create_project"
	if _, err := f.s.ReadReceipt(f.ctx, other, key("project")); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("核对了未开放的操作: %v", err)
	}
	page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{PageQuery: domain.PageQuery{Limit: 10}})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, item := range page.Items {
		if item.Content == sent.Message.Content {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("消息被重复发送 %d 次", n)
	}
	pin := true
	if _, err := f.s.SetConversationPin(f.ctx, domain.ConversationPin{ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID, Pinned: &pin}, key("pin")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ReadReceipt(f.ctx, domain.ReceiptQuery{Operation: "set_conversation_pin", Scope: f.scope}, key("pin")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DeleteScope(f.ctx, f.scope, domain.ScopeDeleteInput{ConfirmName: "群"}, key("drop")); err != nil {
		t.Fatal(err)
	}
	if raw, err := f.s.ReadReceipt(f.ctx, q, m); !errors.Is(err, domain.NotFound) || len(raw) != 0 {
		t.Fatalf("频道删除后取得旧回执: %v", err)
	}
}

func TestReceiptRejectsRetiredChatWrites(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	bot := f.documentBot(t, "助手")
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "测试"}, key("project"))
	if err != nil {
		t.Fatal(err)
	}
	chat := f.directChat(t, bot, project.ID, "项目会话")
	msg := f.directSend(t, chat.ID, "请处理")
	nextRun(t, f.p)
	f.directState(t, chat.ID, domain.RunSucceeded)
	send := domain.ReceiptQuery{Operation: "send_direct_message", TargetID: chat.ID}
	if _, err := f.s.ReadReceipt(f.ctx, send, key(msg.Content)); err != nil {
		t.Fatal(err)
	}
	src := domain.BranchSource{DirectChatID: chat.ID, MessageID: msg.ID}
	branch := createChatBranch(t, f, bot, src, "历史分支")
	fork := domain.ReceiptQuery{Operation: "create_chat_branch", Source: src}
	if _, err := f.s.ReadReceipt(f.ctx, fork, key(branch.Title)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DeleteScope(f.ctx, domain.Scope{ProjectID: project.ID}, domain.ScopeDeleteInput{ConfirmName: project.Name}, key("delete")); err != nil {
		t.Fatal(err)
	}
	for _, check := range []struct {
		q domain.ReceiptQuery
		m domain.Mutation
	}{{send, key(msg.Content)}, {fork, key(branch.Title)}} {
		if raw, err := f.s.ReadReceipt(f.ctx, check.q, check.m); err == nil || len(raw) != 0 {
			t.Fatal("退役会话仍返回可写回执")
		}
	}
	pinned := true
	if _, err := f.s.SetConversationPin(f.ctx, domain.ConversationPin{DirectChatID: chat.ID, Pinned: &pinned}, key("pin")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ReadReceipt(f.ctx, domain.ReceiptQuery{Operation: "set_conversation_pin", TargetID: chat.ID}, key("pin")); err != nil {
		t.Fatal(err)
	}
	if len(f.p.runs) != 0 {
		t.Fatal("核对触发额外执行")
	}
}

func TestReceiptRequiresOriginalAnswerAndSource(t *testing.T) {
	f, release := waitingDirectQuestions(t)
	defer close(release)
	chat := f.directChat(t, f.documentBot(t, "助手"), "", "问答")
	f.directSend(t, chat.ID, "请询问")
	_, question := directPromptForTest(t, f, chat.ID, nextRun(t, f.p), domain.NativeQuestion{Key: "confirm", Text: "选择哪一份？"})
	in := domain.AnswerInput{Version: question.Version, DirectSource: sourceForDirect(question), Text: "第一份"}
	answer, err := f.s.AnswerDecision(f.ctx, question.ID, in, key("answer"))
	if err != nil {
		t.Fatal(err)
	}
	q := domain.ReceiptQuery{Operation: "answer_decision", TargetID: question.ID, Answer: in}
	raw, err := f.s.ReadReceipt(f.ctx, q, key("answer"))
	var confirmed domain.Decision
	if err != nil || json.Unmarshal(raw, &confirmed) != nil || confirmed.AnswerID != answer.AnswerID || confirmed.AnswerMessageID != answer.AnswerMessageID {
		t.Fatalf("答复回执不符: %v", err)
	}
	if _, err := f.s.ReadReceipt(f.ctx, q, key("concurrent")); !errors.Is(err, domain.NotFound) {
		t.Fatalf("误把另一笔答复作原写入: %v", err)
	}
	q.Answer.Version++
	if _, err := f.s.ReadReceipt(f.ctx, q, key("answer")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("错误的版本: %v", err)
	}
	q.Answer.Version--
	q.Answer.DirectSource.MessageID = "other"
	if _, err := f.s.ReadReceipt(f.ctx, q, key("answer")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("错误的来源: %v", err)
	}
}
