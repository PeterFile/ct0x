package platform_test

import (
	"os"
	"testing"
)

func TestBotGroupBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_BOT_GROUP_E2E") != "1" {
		t.Skip("设置 AW_RUN_BOT_GROUP_E2E=1 验证 Bot 群聊")
	}
	f := newFixture(t)
	groupBots(t, f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	runChatBrowser(t, f.s, os.Getenv("AW_GROUP_EVIDENCE"), "bot-group")
}
