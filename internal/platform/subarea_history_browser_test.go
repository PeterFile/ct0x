package platform_test

import (
	"fmt"
	"os"
	"testing"

	"agentworkspace/internal/domain"
)

func TestSubareaHistoryBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_SUBAREAS_E2E") != "1" {
		t.Skip("设置 AW_RUN_SUBAREAS_E2E=1 运行子区消息定位浏览器验证")
	}
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	f.message(t, domain.MessageInput{Content: "频道近况", RecipientMemberIDs: []domain.ID{f.child.ID}}, key("chat"))
	chat := f.next(t)
	defer close(chat.release)
	send := func(run taskRun, text string) {
		t.Helper()
		_, err := f.s.CallMemberTool(f.ctx, run.identity, domain.MemberCall{Name: domain.ToolSendMessage, PayloadSHA256: key(text).PayloadSHA256,
			Input: domain.ToolSendMessageInput{ToolWrite: domain.ToolWrite{IdempotencyKey: text}, Content: text}})
		if err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 120; i++ {
		send(owner, fmt.Sprintf("子区记录%03d", i))
		if i%20 == 0 {
			send(chat, fmt.Sprintf("频道记录%03d", i))
		}
	}
	runChatBrowser(t, f.s, os.Getenv("AW_SUBAREAS_EVIDENCE"), "subarea-history")
}
