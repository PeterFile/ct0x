package platform_test

import (
	"os"
	"testing"
)

func TestBotWorkLogBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_BOT_WORK_LOG_E2E") != "1" {
		t.Skip("设置 AW_RUN_BOT_WORK_LOG_E2E=1 检查 Bot 工作日志与原对话")
	}
	f, _, _, _, run := workLogFixture(t)
	workLogResume(t, f, run.MemberID)
	runChatBrowser(t, f.s, os.Getenv("AW_BOT_WORK_LOG_EVIDENCE"), "bot-work-log")
}
