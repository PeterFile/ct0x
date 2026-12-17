package platform_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestMemberMCPToolGuideAccess(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	admin := teamChat(t, f, "请查一下进度")
	const reader = "read_tool_guide"
	const args = `{"name":"create_task"}`
	if domain.ToolName(reader).Valid() {
		t.Fatal("读取说明不能作为业务工具分配")
	}
	w := f.request("POST", domain.MemberMCPPath, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, "", admin.request.MCPToken)
	list := response[struct {
		Result struct {
			Tools []struct {
				Name        string
				Annotations map[string]bool
				InputSchema json.RawMessage
				Description string
			}
		}
	}](t, w, http.StatusOK)
	var names []string
	for _, tool := range list.Result.Tools {
		names = append(names, tool.Name)
		if tool.Description != "" || strings.Contains(string(tool.InputSchema), `"description":`) {
			t.Fatalf("%s 不应在目录中预载说明", tool.Name)
		}
		if tool.Name != reader {
			if _, present := tool.Annotations["readOnlyHint"]; present {
				t.Errorf("业务工具 %s 不应新增只读标记", tool.Name)
			}
			continue
		}
		var schema struct {
			Properties map[string]struct{ Type string }
			Required   []string
		}
		if json.Unmarshal(tool.InputSchema, &schema) != nil || schema.Properties["name"].Type != "string" || !slices.Equal(schema.Required, []string{"name"}) {
			t.Fatal("读取说明入口必须声明必填字符串 name")
		}
		if !tool.Annotations["readOnlyHint"] {
			t.Fatal("读取说明入口应标记为只读")
		}
	}
	if !slices.Contains(names, reader) || !slices.Contains(names, "create_task") {
		t.Fatalf("接话人缺少读取说明或建任务入口 %v", names)
	}
	guide := toolResponse[struct {
		Name, Description string
		InputSchema       struct {
			AdditionalProperties *bool
			Properties           map[string]json.RawMessage
		}
	}](t, f.tool(admin, domain.MemberMCPPath, reader, args))
	if guide.Name != "create_task" || guide.Description == "" || guide.InputSchema.AdditionalProperties == nil || *guide.InputSchema.AdditionalProperties {
		t.Fatalf("接话人收到错误的说明 %q", guide.Name)
	}
	for _, field := range []string{"requirement_quote", "requirement_message_id"} {
		if guide.InputSchema.Properties[field] == nil {
			t.Fatalf("建任务工具缺少 %s", field)
		}
	}
	denied := func(run taskRun) {
		t.Helper()
		w := f.tool(run, domain.MemberMCPPath, reader, args)
		if problem := libraryToolPayload[domain.Problem](t, response[libraryRPCResult](t, w, http.StatusOK), true); problem.Code != domain.Forbidden {
			t.Errorf("无权建任务时读取说明返回 %s", problem.Code)
		}
	}
	denied(owner)
	setChatDefault(t, f.fixture, f.child.ID, "change responder")
	denied(admin)
	close(admin.release)
	f.waitForSettled(t, admin.identity.TurnID)
	if w := f.tool(admin, domain.MemberMCPPath, reader, args); w.Code != http.StatusUnauthorized {
		t.Fatalf("轮次结束后读取说明返回 HTTP %d", w.Code)
	}
}

func TestMemberMCPToolGuideWithoutRoute(t *testing.T) {
	f, _ := routedFixture(t, testMessageRouter(fixtureDiscussion))
	member := f.member(t, "接话人", domain.Permanent)
	setChatDefault(t, f, member.ID, "default")
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	msg := f.message(t, domain.MessageInput{Content: "上次的结论是什么？"}, key("question"))
	req := nextRun(t, f.p)
	waitForContextRun(t, f, f.scope, member.ID, msg.Message.ID)
	if req.MCPURL != "" || strings.Contains(req.SystemPrompt+req.Prompt, "read_tool_guide") {
		t.Error("无 MCP 时不能提示读取成员工具说明")
	}
}

func TestMemberGuideThenCreateFrontendMember(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	admin := teamChat(t, f, "你新建一个前端成员到群里")
	defer close(admin.release)
	guide := toolResponse[struct{ Name, Description string }](t, f.tool(admin, domain.MemberMCPPath, "read_tool_guide", `{"name":"create_member"}`))
	if guide.Name != "create_member" || guide.Description == "" {
		t.Fatal("管理员未读到增员说明")
	}
	member := toolResponse[domain.Member](t, f.tool(admin, domain.MemberMCPPath, guide.Name, `{"idempotency_key":"frontend","name":"前端成员","role":"前端开发"}`))
	if member.ID == "" || member.CreatorID != f.coordinator.ID || member.Role != "前端开发" || member.TaskID != "" {
		t.Fatal("管理员未在聊天中创建前端成员")
	}
}
