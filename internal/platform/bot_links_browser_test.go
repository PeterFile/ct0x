package platform_test

import (
	"context"
	"os"
	"testing"

	"agentworkspace/internal/domain"
)

func TestBotLinksBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_BOT_LINKS_E2E") != "1" {
		t.Skip("设置 AW_RUN_BOT_LINKS_E2E=1 验证消息中的 Bot 入口")
	}
	f := newDirectFixture(t, false, func(context.Context, domain.RunRequest, func(domain.ProviderEvent) error) string {
		return "已请记忆管理员核对，稍后交给小圆。\n\n代码 `小圆` 和 [小圆](https://example.org) 保留原样。"
	})
	owner := f.documentBot(t, "小云")
	f.documentBot(t, "小圆")
	_, err := f.s.SaveBot(f.ctx, "", domain.BotInput{
		Name: "记忆管理员", Role: "管理记忆", ProviderID: "test", Avatar: domain.BotAvatar{Shape: "capsule", Tint: "blue"},
	}, key("memory-bot"))
	if err != nil {
		t.Fatal(err)
	}
	chat := f.directChat(t, owner, "", "资料整理")
	f.directSend(t, chat.ID, "小云，频道管理员能找到记忆管理员吗？")
	f.directState(t, chat.ID, domain.RunSucceeded)
	if _, err := f.s.ReprobeProviders(f.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "群聊测试", CreateDefaultChannel: true}, key("project")); err != nil {
		t.Fatal(err)
	}
	runChatBrowser(t, f.s, os.Getenv("AW_BOT_LINKS_EVIDENCE"), "bot-links")
}
