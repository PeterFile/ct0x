package httpapi

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestMCPToolParameterGuidance(t *testing.T) {
	type schema struct {
		Properties  map[string]schema
		Items       *schema
		Description string
		Enum        []string
	}
	type tool struct {
		Description string
		InputSchema schema
	}
	tools := make(map[string]tool)
	for _, name := range []domain.ToolName{domain.ToolChannelTodos, domain.ToolCoordinateTask, domain.ToolReadHistory, domain.ToolProposeTaskDecision} {
		description, raw := fetchToolGuide(t, name)
		var fields schema
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatalf("%s 参数定义无法解析 %v", name, err)
		}
		tools[string(name)] = tool{description, fields}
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
