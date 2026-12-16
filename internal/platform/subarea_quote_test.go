package platform_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestSubareaWorkReceivesOnlySelectedQuotes(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	file, err := f.s.UploadAttachment(f.ctx, f.scope, "旧样本.txt", strings.NewReader("仅旧样本使用"), "sample")
	if err != nil {
		t.Fatal(err)
	}
	source := f.message(t, domain.MessageInput{
		Content: "未选中的上文 [旧样本](" + attachmentAPI(f.scope, file) + ")", AttachmentIDs: []domain.ID{file.ID},
		RecipientMemberIDs: []domain.ID{f.coordinator.ID},
	}, key("chat")).Message
	chat := f.next(t)
	publish := func(run taskRun, text string, reply domain.ID) domain.Message {
		t.Helper()
		in := domain.ToolSendMessageInput{ToolWrite: domain.ToolWrite{IdempotencyKey: text}, Content: text, ReplyToMessageID: reply}
		result, err := f.s.CallMemberTool(f.ctx, run.identity, domain.MemberCall{Name: domain.ToolSendMessage, Input: in, PayloadSHA256: key(text).PayloadSHA256})
		if err != nil {
			t.Fatal(err)
		}
		return result.(domain.MessageResult).Message
	}
	main := publish(chat, "日期统一用本地时间", source.ID)
	area := publish(owner, "金额保留两位小数", "")
	noise := publish(owner, "相邻的未选中消息", "")
	close(chat.release)
	close(owner.release)
	target := openSubarea(t, f.fixture, "订单导出", f.child.ID)
	first := f.next(t)
	repeated := storedSourceMessage(t, f.fixture, domain.MessageInput{Content: "继续修改导出的标题"}, key("repeated"))
	forwarded := storedSourceMessage(t, f.fixture, domain.MessageInput{Content: "表格使用横向布局"}, key("forwarded"))
	if _, err := f.s.SyncMessage(f.ctx, f.scope, forwarded.ID, domain.SyncMessageInput{TaskID: target.ID}, key("sync")); err != nil {
		t.Fatal(err)
	}
	expected := make(map[domain.ID]domain.Message)
	for _, item := range []struct {
		text  string
		quote domain.Message
	}{{"继续修改导出的日期", main}, {"继续修改导出的金额", area}, {repeated.Content, repeated}} {
		input := domain.MessageInput{SubareaID: target.ID, Content: item.text, ReplyToMessageID: item.quote.ID}
		sent := f.routedMessage(t, input, key(item.text), fixtureRouteSpec{}).Message
		if sent.SubareaID != target.ID || sent.ReplyToMessageID != item.quote.ID || sent.QuoteExcerpt != item.quote.Content {
			t.Fatalf("追加位置或原始引用有误 %q", item.text)
		}
		expected[sent.ID] = item.quote
	}
	close(first.release)
	run := f.next(t)
	defer close(run.release)
	if run.identity.MemberID != f.child.ID || run.identity.TaskID != target.ID {
		t.Fatal("跨区引用改变了负责人或执行任务")
	}
	var packet struct {
		Pending []domain.Message `json:"pending"`
	}
	if err := json.Unmarshal([]byte(run.request.Prompt), &packet); err != nil {
		t.Fatal(err)
	}
	for _, message := range packet.Pending {
		quote, ok := expected[message.ID]
		if !ok {
			continue
		}
		if message.SubareaID != target.ID || message.ReplyToMessageID != quote.ID || message.QuoteExcerpt != quote.Content || message.QuotedSourceKind != quote.SourceKind {
			t.Errorf("执行端收到 %q 的引用为 %q，应为 %q", message.Content, message.QuoteExcerpt, quote.Content)
		}
		delete(expected, message.ID)
	}
	if len(expected) != 0 {
		t.Fatal("未收到全部追加")
	}
	if strings.Count(run.request.Prompt, forwarded.Content) != 1 {
		t.Fatal("同步消息应只传入一份原话")
	}
	for _, hidden := range []string{noise.Content, "未选中的上文", string(source.ID), string(file.ID), string(forwarded.ID)} {
		if strings.Contains(run.request.Prompt, hidden) {
			t.Fatal("工作输入带入了未选中的消息或附件")
		}
	}
	_, err = f.s.CallMemberTool(f.ctx, run.identity, domain.MemberCall{Name: domain.ToolReadAttachment, Input: domain.ToolReadAttachmentInput{AttachmentID: file.ID}})
	if !errors.Is(err, domain.NotFound) {
		t.Fatalf("引用答复不应授权读取上文附件 %v", err)
	}
}
