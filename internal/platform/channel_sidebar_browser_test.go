package platform_test

import (
	"os"
	"testing"

	"agentworkspace/internal/domain"
)

func TestChannelSidebarBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_CHANNEL_SIDEBAR_E2E") != "1" {
		t.Skip("设置 AW_RUN_CHANNEL_SIDEBAR_E2E=1 检查频道侧栏和成员入口")
	}
	f := newFixture(t)
	name := "头脑风暴群"
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{Name: &name}, key("rename")); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []struct{ name, shape, tint string }{
		{"Talos", "sparkle", "orange"}, {"研究员", "hex", "magenta"},
		{"编码助手", "teardrop", "brown"}, {"实验员", "capsule", "cyan"},
	} {
		bot, err := f.s.SaveBot(f.ctx, "", domain.BotInput{
			Name: entry.name, Avatar: domain.BotAvatar{Shape: entry.shape, Tint: entry.tint}, Role: "协作", ProviderID: "test",
		}, key("bot-"+entry.name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{BotID: bot.ID}, key("join-"+entry.name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	runChatBrowser(t, f.s, os.Getenv("AW_CHANNEL_SIDEBAR_EVIDENCE"), "channel-sidebar")
}
