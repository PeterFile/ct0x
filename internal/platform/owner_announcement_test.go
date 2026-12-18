package platform

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestOwnerAnnouncementKeepsDeliveryLimits(t *testing.T) {
	const limit = "仅模拟登录，跨用户共享仍未验证。"
	for _, intro := range []string{"", strings.Repeat("正在检查页面。", 100)} {
		got := ownerAnnouncement("共享看板"+strings.Repeat("需求", 50), intro+"\n"+limit)
		if !strings.Contains(got, "本轮执行（共享看板") || !strings.Contains(got, limit) || len(got) > 240 || !utf8.ValidString(got) || strings.Contains(got, "已完成：") || strings.Contains(got, "完整报告") != (intro != "") {
			t.Fatal(got)
		}
	}
}
