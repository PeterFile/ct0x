package platform

import (
	"testing"

	"agentworkspace/internal/domain"
)

func TestDirectHandoffSuggestionExclusions(t *testing.T) {
	key := func(text string) string {
		return directTaskKey(domain.DirectChat{}, domain.DirectLocalInput, domain.DirectMessageInput{Content: text})
	}
	for _, text := range []string{"@Yuan\u2028核对销售报表", " @Yuan Chen 说：核对销售报表",
		"发给小圆：\u0085核对销售报表", "给小圆发消息：说：核对销售报表"} {
		if canSuggestBot(text) || key(text) != "" {
			t.Fatal("交接或转述计入了重复工作", text)
		}
	}
	for _, text := range []string{"核对本周的 @ 规则清单", "@ 规则说明整理清单", "整理发给小圆：核对报告的流程"} {
		if key(text) == "" {
			t.Fatal("普通正文中的符号或例句被当成交接", text)
		}
	}
	if requestedTeam("列出 @ 规则").kind != "" || key("列出 @ 规则") != "" {
		t.Fatal("列出符号规则不应触发团队动作")
	}
	if task := key("核对本周销售报表数据"); task == "" || task != key("核对上周销售报表数据") {
		t.Fatal("普通工作仍应按相同任务识别")
	}
}
