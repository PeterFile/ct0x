package platform_test

import (
	"context"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"agentworkspace/internal/domain"
)

func TestDirectMemoryBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_DIRECT_CHAT_E2E") != "1" {
		t.Skip("设置 AW_RUN_DIRECT_CHAT_E2E=1 验证私聊记忆")
	}
	var runs atomic.Int32
	f := newDirectFixture(t, true, func(_ context.Context, req domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		round := runs.Add(1)
		if strings.Contains(req.Prompt, "请记住并保密") || strings.Contains(req.Prompt, "你这次调用了哪些记忆") {
			t.Error("本机记忆指令进入了模型输入")
		}
		switch round {
		case 1:
			if !strings.Contains(req.Prompt, "周报周五归档") {
				t.Error("首轮未收到已保存的记忆")
			}
			return "已整理好时间表。"
		case 2:
			if !strings.Contains(req.Prompt, "月报月底归档") || strings.Contains(req.Prompt, "周报周五归档") || req.NativeSessionID != "" {
				t.Error("变更后未刷新记忆和会话")
			}
			return "已调整时间表。"
		case 3:
			if strings.Contains(req.Prompt, "归档") || req.NativeSessionID != "" {
				t.Error("遗忘后仍携带旧记忆或会话")
			}
			return "已重新核对。"
		default:
			t.Error("意外触发私聊执行")
			return "额外执行"
		}
	})
	bot := f.documentBot(t, "日程小助理")
	f.directChat(t, bot, "", "核对计划")
	runChatBrowser(t, f.s, os.Getenv("AW_DIRECT_CHAT_EVIDENCE"), "direct-memory")
	if runs.Load() != 3 || len(f.readBotMemory(t, bot).Items) != 0 {
		t.Fatal("私聊轮数或记忆终态不符")
	}
}
