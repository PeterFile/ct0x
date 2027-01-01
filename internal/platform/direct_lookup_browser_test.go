package platform_test

import (
	"os"
	"testing"

	"agentworkspace/internal/domain"
)

func TestDirectLookupBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_DIRECT_LOOKUP_E2E") != "1" {
		t.Skip("设置 AW_RUN_DIRECT_LOOKUP_E2E=1 验证主 Bot 查询公开名册")
	}
	f, chat := teamFixture(t, "不应启动模型")
	saveLookupBot(t, f, "", "小圆", "整理收据并按日期核对报销单", "round")
	saveLookupBot(t, f, "", "小圆助理", "归档文件", "assistant")
	saveLookupBot(t, f, "", "QA Lead", "核查进度", "upper")
	saveLookupBot(t, f, "", "qa Lead", "核查版本", "lower")
	runChatBrowser(t, f.s, os.Getenv("AW_DIRECT_LOOKUP_EVIDENCE"), "direct-lookup")
	assertLookupIdle(t, f)
	chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{})
	if err != nil || len(chats.Items) != 1 || chats.Items[0].ID != chat.ID {
		t.Fatal("名册查询额外开了私聊", err)
	}
}
