package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"unicode"

	"agentworkspace/internal/domain"
)

func TestMCPToolGuideSchema(t *testing.T) {
	s := serverFor(t, apiStub{auth: func(string) (domain.ExecutionIdentity, error) {
		return domain.ExecutionIdentity{MemberID: "member"}, nil
	}}, DefaultAddress)
	headers := http.Header{"Accept": {"application/json, text/event-stream"}, "Authorization": {"Bearer private"}}
	hints := map[domain.ToolName][]string{
		domain.ToolListMembers:           {"teammates", "only when"},
		domain.ToolCreateMember:          {"invite_member_id", "profile_id", "task_id", "source_message_id", "delegate_work"},
		domain.ToolPublishRunExplanation: {"public", "searchable", "reasoning"},
		domain.ToolCreateTask:            {"default responder", "requirement_quote", "verbatim", "requirement_message_id", "assignee_member_id", "handoff_files", "relative"},
	}
	seen := make(map[string]bool)
	for _, tool := range memberTools {
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read_tool_guide","arguments":{"name":%q}}}`, tool.Name)
		w := callHTTP(t, s, "POST", domain.MemberMCPPath, body, headers)
		var reply struct {
			Result struct {
				Content []struct{ Type, Text string }
				IsError bool
			}
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Result.IsError ||
			len(reply.Result.Content) != 1 || reply.Result.Content[0].Type != "text" {
			t.Fatalf("%s 说明读取失败 %s", tool.Name, w.Body)
		}
		var guide struct {
			Name        domain.ToolName
			Description string
			InputSchema json.RawMessage
		}
		if !DecodeStrictJSONObject([]byte(reply.Result.Content[0].Text), &guide) || guide.Name != tool.Name {
			t.Fatalf("%s 应只返回本工具的说明和参数定义", tool.Name)
		}
		if strings.TrimSpace(guide.Description) == "" || seen[guide.Description] ||
			strings.IndexFunc(guide.Description, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0 {
			t.Errorf("%s 缺少独立的英文说明 %q", tool.Name, guide.Description)
		}
		seen[guide.Description] = true
		for _, hint := range hints[tool.Name] {
			if !strings.Contains(guide.Description, hint) {
				t.Errorf("%s 说明缺少 %q", tool.Name, hint)
			}
		}
		if want, err := json.Marshal(tool.Schema); err != nil || !bytes.Equal(guide.InputSchema, want) {
			t.Errorf("%s 参数定义与实际工具不符 %s", tool.Name, guide.InputSchema)
		}
	}
}
