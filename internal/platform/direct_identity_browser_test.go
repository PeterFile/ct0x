package platform_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestDirectIdentityBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_HANDOFF_E2E") != "1" {
		t.Skip("设置 AW_RUN_HANDOFF_E2E=1 核对平台消息与收件人身份")
	}
	const create = "帮我创建两个 Bot，一个做市场调研，一个负责文案"
	const task = "校对星🌙助理写的旧稿和星🌙的清单"
	f := newDirectFixture(t, true, func(_ context.Context, req domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		switch {
		case req.SingleUse && strings.Contains(req.Prompt, create):
			return strings.NewReplacer("市场调研员", "星🌙", "文案助手", "星🌙助理").Replace(teamResponse)
		case req.SingleUse && strings.Contains(req.Prompt, task):
			return "本次校对只需补齐日期"
		default:
			t.Error("打开身份时出现意外执行")
			return "非预期输入"
		}
	})
	chat := f.directChat(t, f.documentBot(t, "总管"), "", "协作资料")
	sendTeamRequest(t, f, chat.ID, create)
	nextRun(t, f.p)
	f.directState(t, chat.ID, domain.RunSucceeded)
	var peer domain.ID
	for _, bot := range teamBotCount(t, f, 3) {
		if bot.Name == "星🌙助理" {
			peer = bot.ID
		}
	}
	if peer == "" {
		t.Fatal("没有建立实际收件人")
	}
	localHandoff(t, f, chat.ID, "记住，不要私下联系其他 Bot，先问我", "ask")
	msg := localHandoff(t, f, chat.ID, "发给星🌙助理："+task, "single")
	state, err := f.s.DirectActivity(f.ctx, chat.ID)
	if err != nil || len(state.Handoffs) != 1 || state.Handoffs[0].RecipientID != peer || state.Handoffs[0].Content != task || state.Handoffs[0].Blocked {
		t.Fatal("待审地址或正文不符", err)
	}
	if _, err = f.s.DecideHandoff(f.ctx, chat.ID, msg.ID, domain.HandoffDecision{Action: "confirm"}, key("confirm")); err != nil {
		t.Fatal(err)
	}
	nextRun(t, f.p)
	delivery := handoffReceiver(t, f, peer)
	f.directState(t, delivery.ID, domain.RunSucceeded)
	runChatBrowser(t, f.s, os.Getenv("AW_HANDOFF_EVIDENCE"), "direct-identity")
	if chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{}); err != nil || len(chats.Items) != 2 || len(f.p.runs) != 0 {
		t.Fatal("打开资料重发消息或创建了私聊", err)
	}
	t.Logf("source=%s message=%s recipient=%s delivery=%s", chat.ID, msg.ID, peer, delivery.ID)
}
