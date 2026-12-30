package platform_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestDirectTeamBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_DIRECT_TEAM_E2E") != "1" {
		t.Skip("设置 AW_RUN_DIRECT_TEAM_E2E=1 验证私聊规划和创建 Bot")
	}
	f := newDirectFixture(t, true, func(_ context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) string {
		if strings.Contains(req.Prompt, "的营业报表") && !strings.Contains(req.SystemPrompt, "dr eggbot") {
			if !strings.Contains(req.SystemPrompt, "create_team") {
				return "已整理营业报表。"
			}
			if !req.SingleUse || req.NativeSessionID != "" || req.MCPToken != "" || req.OpenQuestion == nil {
				t.Error("建议轮次错误地复用了会话或变更了工作能力")
			}
			return `{"reply":"报表已整理。","proposal":{"kind":"create_team","bots":[{"name":"报表专员","role":"整理营业报表"}]}}`
		}
		if !req.SingleUse || req.NativeSessionID != "" || !strings.Contains(req.SystemPrompt, "dr eggbot") || req.MCPToken != "" || req.OpenQuestion != nil {
			t.Error("建队轮次未隔离会话或收到越权工具")
		}
		if err := emit(domain.ProviderEvent{Activity: &domain.ProviderActivity{Phase: domain.LiveResponding, Text: "模型的中间提案"}}); err != nil {
			t.Error(err)
		}
		switch {
		case strings.Contains(req.Prompt, "产品发布"):
			return teamResponse
		case strings.Contains(req.Prompt, "校对"):
			return `{"reply":"规划一位校对助手。","proposal":{"kind":"create_team","bots":[{"name":"校对员","role":"检查文案错漏"}]}}`
		case strings.Contains(req.Prompt, "财务"):
			return `{"reply":"可考虑配置财务助手。","proposal":{"kind":"create_team","bots":[{"name":"财务分析员","role":"核对凭证"}]}}`
		default:
			t.Error("收到未预期的任务")
			return "未知任务"
		}
	})
	f.directChat(t, f.documentBot(t, "总管"), "", "工作安排")
	runChatBrowser(t, f.s, os.Getenv("AW_DIRECT_CHAT_EVIDENCE"), "direct-team")
	for _, bot := range teamBotCount(t, f, 4) {
		if bot.Name == "财务分析员" {
			t.Error("忽略的方案仍然创建了 Bot")
		}
	}
}
