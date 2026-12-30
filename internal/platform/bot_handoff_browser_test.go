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
		if req.SingleUse && strings.Contains(req.Prompt, "检查三月报表") && !strings.Contains(req.Prompt, "四月报表") {
			return "三月报表有两行缺日期"
		}
		if !req.SingleUse && strings.Contains(req.Prompt, "三月报表有两行缺日期") && strings.Contains(req.Prompt, "告诉我结论") {
			return "请补上两处日期"
		}
		t.Error("出现未同意的交接或漏掉已返回的结果")
		return "交接输入错误"
	})
	source := f.directChat(t, f.documentBot(t, "小云"), "", "工作日报")
	recipient := f.documentBot(t, "小圆")
	runChatBrowser(t, f.s, os.Getenv("AW_HANDOFF_EVIDENCE"), "bot-handoff")
	settings, err := f.s.BotMessaging(f.ctx)
	if err != nil || settings.Enabled {
		t.Fatal("浏览器关闭互发未生效", err)
	}
	if _, err := f.s.SendDirectMessage(f.ctx, source.ID, domain.DirectMessageInput{Content: "@小圆 请核对", LocalInput: true}, key("disabled")); err == nil {
		t.Fatal("全局关闭后仍能发起交接")
	}
	received := handoffReceiver(t, f, recipient)
	f.directState(t, received.ID, domain.RunSucceeded)
	if len(f.p.runs) != 2 {
		t.Fatalf("预期交接和追问各执行一次，实际 %d", len(f.p.runs))
	}
}
