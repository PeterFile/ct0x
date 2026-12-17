package platform_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestDefaultFollowupRebuildRetainsRecentAndQuotedMessages(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "接话人", domain.Permanent)
	setChatDefault(t, f, member.ID, "default")
	f.p.run = func(_ context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &at, Text: "已检查。" + strings.Repeat("具体输出。", 256)}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	send := func(content string, quote domain.ID) (domain.Message, domain.RunRequest) {
		t.Helper()
		m := f.message(t, domain.MessageInput{Content: content, ReplyToMessageID: quote}, key(content)).Message
		req := nextRun(t, f.p)
		waitForContextRun(t, f, f.scope, member.ID, m.ID)
		return m, req
	}
	first, _ := send(strings.Repeat("标题", 160)+"引文末尾", "")
	for i := range 6 {
		send(fmt.Sprintf("过去的闲聊%d", i), "")
	}
	latest, _ := send("改一下入口文案", "")
	trigger, req := send("对比第一段和刚才的入口文案", first.ID)
	for _, want := range []string{trigger.Content, latest.Content, "引文末尾", "已检查。", `"excerpt_only":true`} {
		if !strings.Contains(req.Prompt, want) {
			t.Errorf("缺少 %s", want)
		}
	}
	if strings.Contains(req.Prompt, "过去的闲聊0") || strings.Contains(req.Prompt, strings.Repeat("具体输出。", 64)) {
		t.Fatal("带入了陈旧闲聊或整段输出")
	}
	if prompt := req.SystemPrompt + readTurn(t, req).Instructions; strings.Contains(prompt, "small edits directly") || strings.Contains(prompt, "separate worktree") || strings.Contains(prompt, "original directory") {
		t.Fatal("未选择目录时仍引导成员修改或提交项目文件")
	}
	t.Logf("followup_prompt_bytes=%d system_bytes=%d", len(req.Prompt), len(req.SystemPrompt))
}

func TestChatPromptDefaultsToShortReplies(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "接话人", domain.Permanent)
	setChatDefault(t, f, member.ID, "default")
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"介绍一下这个项目", "这是什么时候的项目", "你觉得这个项目叫什么好？", "详细讲讲架构，给我示例代码。"} {
		msg := f.message(t, domain.MessageInput{Content: text}, key(text))
		req := nextRun(t, f.p)
		waitForContextRun(t, f, f.scope, member.ID, msg.Message.ID)
		if !strings.Contains(req.Prompt, text) {
			t.Fatalf("没有传递用户原话 %q", text)
		}
		for _, guidance := range []string{
			"user's language", "everyday chat", "one or two short sentences of plain text", "one concrete reason",
			"quietly", "only what's new", "discussion summaries", "independent deliverables", "details, code or formatting",
		} {
			if !strings.Contains(req.SystemPrompt, guidance) {
				t.Fatalf("%q 缺少聊天指引 %q", text, guidance)
			}
		}
	}
}

func TestSubareaChatStyleExcludesWork(t *testing.T) {
	f := collaborationSetup(t, false)
	work := f.next(t)
	defer close(work.release)
	f.message(t, domain.MessageInput{SubareaID: f.task.ID, Content: "你觉得这个名字怎么样？", RecipientMemberIDs: []domain.ID{f.child.ID}}, key("opinion"))
	guest := f.next(t)
	defer close(guest.release)
	const style = "one or two short sentences"
	if !strings.Contains(guest.request.SystemPrompt, style) || strings.Contains(work.request.SystemPrompt, style) {
		t.Fatal("子区短答指引应发给聊天成员，不应限制任务执行")
	}
}
