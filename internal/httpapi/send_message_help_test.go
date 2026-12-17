package httpapi

import (
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestSendMessageHelp(t *testing.T) {
	description, _ := fetchToolGuide(t, domain.ToolSendMessage)
	for _, hint := range []string{
		"public", "private", "partial delivery", "full delivery", "as_reply=true",
		"default responder", "forward_question=true", `content=""`, "recipient_member_ids",
	} {
		if !strings.Contains(description, hint) {
			t.Errorf("send_message 工具说明缺少 %q", hint)
		}
	}
}
