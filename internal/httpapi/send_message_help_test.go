package httpapi

import (
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestSendMessageHelp(t *testing.T) {
	for _, tool := range memberTools {
		if tool.Name != domain.ToolSendMessage {
			continue
		}
		for _, hint := range []string{
			"public", "private", "partial delivery", "full delivery", "as_reply=true",
			"default responder", "forward_question=true", `content=""`, "recipient_member_ids",
		} {
			if !strings.Contains(tool.Description, hint) {
				t.Errorf("send_message 工具说明缺少 %q", hint)
			}
		}
		return
	}
	t.Fatal("成员工具缺少 send_message")
}
