package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"unicode"

	"agentworkspace/internal/domain"
)

func fetchToolGuide(t *testing.T, name domain.ToolName) (string, json.RawMessage) {
	t.Helper()
	s := serverFor(t, apiStub{auth: func(string) (domain.ExecutionIdentity, error) {
		return domain.ExecutionIdentity{MemberID: "member"}, nil
	}}, DefaultAddress)
	headers := http.Header{"Accept": {"application/json, text/event-stream"}, "Authorization": {"Bearer private"}, "Mcp-Protocol-Version": {domain.MemberMCPVersion}}
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read_tool_guide","arguments":{"name":%q}}}`, name)
	w := callHTTP(t, s, "POST", domain.MemberMCPPath, body, headers)
	var reply struct {
		Result struct {
			Content []struct{ Type, Text string }
			IsError bool
		}
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Result.IsError ||
		len(reply.Result.Content) != 1 || reply.Result.Content[0].Type != "text" {
		t.Fatalf("%s 说明读取失败 %s", name, w.Body)
	}
	var guide struct {
		Name        domain.ToolName
		Description string
		InputSchema json.RawMessage
	}
	if !DecodeStrictJSONObject([]byte(reply.Result.Content[0].Text), &guide) || guide.Name != name {
		t.Fatalf("%s 应只返回本工具的说明和参数定义", name)
	}
	return guide.Description, guide.InputSchema
}

func TestMCPToolGuideSchema(t *testing.T) {
	hints := map[domain.ToolName][]string{
		domain.ToolListMembers:           {"teammates", "only when"},
		domain.ToolCreateMember:          {"invite_member_id", "profile_id", "task_id", "source_message_id", "delegate_work"},
		domain.ToolPublishRunExplanation: {"public", "searchable", "reasoning"},
		domain.ToolProposeMemory:         {"user review", "pending", "behavior rules", "source", "untrusted", "credentials"},
		domain.ToolCreateTask:            {"default responder", "concise", "short", "requirement_quote", "verbatim", "requirement_message_id", "assignee_member_id", "handoff_files", "relative"},
	}
	seen := make(map[string]bool)
	for _, tool := range memberTools {
		description, schema := fetchToolGuide(t, tool.Name)
		if strings.TrimSpace(description) == "" || seen[description] ||
			strings.IndexFunc(description, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0 {
			t.Errorf("%s 缺少独立的英文说明 %q", tool.Name, description)
		}
		seen[description] = true
		for _, hint := range hints[tool.Name] {
			if !strings.Contains(description, hint) {
				t.Errorf("%s 说明缺少 %q", tool.Name, hint)
			}
		}
		var input struct{ AdditionalProperties *bool }
		if json.Unmarshal(schema, &input) != nil || input.AdditionalProperties == nil || *input.AdditionalProperties {
			t.Errorf("%s 的实际参数定义必须拒绝额外字段", tool.Name)
		}
		if want, err := json.Marshal(tool.Schema); err != nil || !bytes.Equal(schema, want) {
			t.Errorf("%s 参数定义与实际工具不符 %s", tool.Name, schema)
		}
		if tool.Name == domain.ToolCreateTask {
			var parsed toolSchema
			if err := json.Unmarshal(schema, &parsed); err != nil || parsed.Properties == nil {
				t.Fatalf("create_task 参数定义解析失败 %v", err)
			}
			titleDesc := (*parsed.Properties)["title"].Description
			if titleDesc == "" || strings.IndexFunc(titleDesc, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0 ||
				!strings.Contains(strings.ToLower(titleDesc), "concise") || !strings.Contains(strings.ToLower(titleDesc), "verbatim") {
				t.Errorf("create_task title 字段缺少简洁英文说明 %q", titleDesc)
			}
		}
	}
}

func checkCatalogSchema(t *testing.T, name string, raw json.RawMessage, full toolSchema) {
	t.Helper()
	var schema toolSchema
	if !DecodeStrictJSONObject(raw, &schema) || bytes.Contains(raw, []byte(`"description":`)) {
		t.Fatalf("%s 的目录参数无效或预载了说明", name)
	}
	var check func(string, toolSchema, toolSchema)
	check = func(path string, got, want toolSchema) {
		t.Helper()
		if got.Type != want.Type || !slices.Equal(got.Required, want.Required) || !slices.Equal(got.Enum, want.Enum) || got.Minimum != want.Minimum || got.Maximum != want.Maximum {
			t.Fatalf("%s 的目录参数与工具定义不一致", path)
		}
		switch want.Type {
		case "object":
			if got.Properties == nil || len(*got.Properties) != len(*want.Properties) || got.AdditionalProperties == nil || *got.AdditionalProperties {
				t.Fatalf("%s 的对象字段不完整或允许未知字段", path)
			}
			for key, field := range *want.Properties {
				check(path+"."+key, (*got.Properties)[key], field)
			}
		case "array":
			if got.Items == nil {
				t.Fatalf("%s 缺少数组元素定义", path)
			}
			check(path+"[]", *got.Items, *want.Items)
		}
	}
	check(name, schema, full)
}

func TestToolGuideLimits(t *testing.T) {
	for _, tc := range []struct {
		tool  domain.ToolName
		field string
		size  int
	}{
		{domain.ToolDelegateWork, "question", 4096},
		{domain.ToolHandbackWork, "report", 8192},
		{domain.ToolProposeMemory, "content", 8192},
		{domain.ToolProposeMemory, "source", 2048},
		{domain.ToolReadHistory, "query", 2048},
	} {
		_, raw := fetchToolGuide(t, tc.tool)
		var input toolSchema
		if err := json.Unmarshal(raw, &input); err != nil || input.Properties == nil {
			t.Fatalf("%s 工具字段无效 %v", tc.tool, err)
		}
		field := (*input.Properties)[tc.field]
		if !strings.Contains(field.Description, fmt.Sprintf("%d UTF-8 bytes", tc.size)) || bytes.Contains(raw, []byte(`"maxLength"`)) {
			t.Errorf("%s.%s 需按 UTF-8 字节说明上限，实际为 %q", tc.tool, tc.field, field.Description)
		}
	}
}
