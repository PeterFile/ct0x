package platform_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestBotLinksBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_BOT_LINKS_E2E") != "1" {
		t.Skip("设置 AW_RUN_BOT_LINKS_E2E=1 验证消息中的 Bot 入口")
	}
	release := make(chan struct{})
	defer close(release)
	f := newDirectFixture(t, false, func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) string {
		if strings.Contains(req.Prompt, "核对流式入口") {
			stream := domain.ProviderActivity{Phase: domain.LiveResponding, Text: "请小圆核对 git://host/(@小圆)/ref 和 `小圆`。"}
			if err := emit(domain.ProviderEvent{Activity: &stream}); err != nil {
				t.Error(err)
				return ""
			}
			select {
			case <-ctx.Done():
				return ""
			case <-release:
				return "核对完毕"
			}
		}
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
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "群聊测试", CreateDefaultChannel: true}, key("project"))
	if err != nil {
		t.Fatal(err)
	}
	f.scope = domain.Scope{ProjectID: project.ID, ChannelID: project.DefaultChannelID}
	var recipients []domain.ID
	for _, role := range []string{"文字", "表格"} {
		member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{
			Name: "双人校对", Role: role, ProviderID: "test", Lifecycle: domain.Permanent,
		}, key("join-"+role))
		if err != nil {
			t.Fatal(err)
		}
		recipients = append(recipients, member.ID)
	}
	f.message(t, domain.MessageInput{Content: "请双人校对分别核对", RecipientMemberIDs: recipients}, key("review"))
	runChatBrowser(t, f.s, os.Getenv("AW_BOT_LINKS_EVIDENCE"), "bot-links")
}
