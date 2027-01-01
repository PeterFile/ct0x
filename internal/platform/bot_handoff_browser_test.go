package platform_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestBotHandoffBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_HANDOFF_E2E") != "1" {
		t.Skip("设置 AW_RUN_HANDOFF_E2E=1 验证私聊交接、回传和权限")
	}
	f := newDirectFixture(t, true, func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) string {
		if strings.Contains(req.Prompt, "只在接收方主聊使用") || req.SingleUse && strings.Contains(req.Prompt, "周五核对蓝表") {
			t.Error("交接继承了保密记忆")
		}
		if req.SingleUse && strings.Contains(req.Prompt, "检查三月报表") && !strings.Contains(req.Prompt, "四月报表") {
			return "三月报表有两行缺日期"
		}
		if !req.SingleUse && strings.Contains(req.Prompt, "三月报表有两行缺日期") && strings.Contains(req.Prompt, "告诉我结论") && strings.Contains(req.Prompt, "周五核对蓝表") {
			return "请补上两处日期"
		}
		t.Error("出现未同意的交接或漏掉已返回的结果")
		return "交接输入错误"
	})
	source := f.directChat(t, f.documentBot(t, "小云"), "", "工作日报")
	peer, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: "小圆", Role: "校对", ProviderID: "test",
		Avatar: domain.BotAvatar{Shape: "leaf", Tint: "cyan"}}, key("peer"))
	if err != nil {
		t.Fatal(err)
	}
	private := true
	f.applyBotMemory(t, f.readBotMemory(t, source.BotID), domain.MemoryAction{Action: "save", Content: "周五核对蓝表", Private: &private}, "private-sender")
	f.applyBotMemory(t, f.readBotMemory(t, peer.ID), domain.MemoryAction{Action: "save", Content: "只在接收方主聊使用", Private: &private}, "private-peer")
	runChatBrowser(t, f.s, os.Getenv("AW_HANDOFF_EVIDENCE"), "bot-handoff")
	settings, err := f.s.BotMessaging(f.ctx)
	if err != nil || settings.Enabled {
		t.Fatal("浏览器关闭互发未生效", err)
	}
	if _, err := f.s.SendDirectMessage(f.ctx, source.ID, domain.DirectMessageInput{Content: "@小圆 请核对", LocalInput: true}, key("disabled")); err == nil {
		t.Fatal("全局关闭后仍能发起交接")
	}
	received := handoffReceiver(t, f, peer.ID)
	t.Logf("source_chat_id=%s sender_id=%s delivery_chat_id=%s recipient_id=%s", source.ID, source.BotID, received.ID, peer.ID)
	f.directState(t, received.ID, domain.RunSucceeded)
	if len(f.p.runs) != 2 {
		t.Fatalf("预期交接和追问各执行一次，实际 %d", len(f.p.runs))
	}
}
