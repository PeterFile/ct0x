package httpapi

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestMCPToolParameterGuidance(t *testing.T) {
	s := serverFor(t, apiStub{auth: func(string) (domain.ExecutionIdentity, error) {
		return domain.ExecutionIdentity{MemberID: "member"}, nil
	}}, DefaultAddress)
	headers := http.Header{"Accept": {"application/json, text/event-stream"}, "Authorization": {"Bearer private"}, "Mcp-Protocol-Version": {domain.MemberMCPVersion}}
	w := callHTTP(t, s, "POST", domain.MemberMCPPath, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, headers)
	type schema struct {
		Properties  map[string]schema
		Items       *schema
		Description string
		Enum        []string
	}
	type tool struct {
		Name, Description string
		InputSchema       schema
	}
	var list struct{ Result struct{ Tools []tool } }
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || w.Code != http.StatusOK {
		t.Fatalf("tools/list HTTP %d: %v", w.Code, err)
	}
	tools := make(map[string]tool)
	for _, def := range list.Result.Tools {
		tools[def.Name] = def
	}
	for _, tc := range []struct {
		tool, field string
		values      []string
	}{
		{"channel_todos", "action", []string{"list", "add", "update"}},
		{"coordinate_task", "action", []string{"append", "pause", "resume"}},
		{"read_history", "kind", []string{"message", "task", "report", "execution", "experience"}},
	} {
		field := tools[tc.tool].InputSchema.Properties[tc.field]
		slices.Sort(field.Enum)
		slices.Sort(tc.values)
		if !slices.Equal(field.Enum, tc.values) || field.Description == "" {
			t.Errorf("%s.%s 取值 %q，说明 %q", tc.tool, tc.field, field.Enum, field.Description)
		}
	}
	source := tools["coordinate_task"].InputSchema.Properties["source_message_id"].Description
	if !strings.Contains(source, "append") || !strings.Contains(source, "resume") {
		t.Error("任务追加和恢复都需指定本轮用户原话")
	}
	coord := tools["coordinate_task"].Description
	for _, state := range []string{"pause_state", "requested", "paused"} {
		if !strings.Contains(coord, state) {
			t.Errorf("暂停回执说明缺少 %s", state)
		}
	}
	fields := tools["propose_task_decision"].InputSchema.Properties
	items := fields["items"]
	if !strings.Contains(items.Description, "top-level") {
		t.Error("互斥限制应指明顶层参数，题目内的 options 仍然必填")
	}
	if items.Items == nil || !slices.Equal(items.Items.Properties["kind"].Enum, []string{"yes_no", "single", "multiple"}) || items.Items.Properties["options"].Items == nil {
		t.Fatal("题目应包含题型和选项")
	}
	for _, name := range []string{"options", "recommended"} {
		if !strings.Contains(items.Description, name) || fields[name].Description == "" {
			t.Errorf("未说明 items 与顶层 %s 互斥", name)
		}
	}
}
