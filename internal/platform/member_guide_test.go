package platform_test

import (
	"net/http"
	"slices"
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
				InputSchema struct {
					Required   []string
					Properties map[string]struct{ Type string }
				}
			}
		}
	}](t, w, http.StatusOK)
	var names []string
	for _, tool := range list.Result.Tools {
		names = append(names, tool.Name)
		if tool.Name != reader {
			if _, present := tool.Annotations["readOnlyHint"]; present {
				t.Errorf("业务工具 %s 不应新增只读标记", tool.Name)
			}
			continue
		}
		schema := tool.InputSchema
		if !tool.Annotations["readOnlyHint"] || !slices.Equal(schema.Required, []string{"name"}) ||
			len(schema.Properties) != 1 || schema.Properties["name"].Type != "string" {
			t.Fatalf("读取说明应为仅接收 name 的只读入口 %+v", tool)
		}
	}
	if !slices.Contains(names, reader) || !slices.Contains(names, "create_task") {
		t.Fatalf("接话人缺少读取说明或建任务入口 %v", names)
	}
	guide := toolResponse[struct{ Name string }](t, f.tool(admin, domain.MemberMCPPath, reader, args))
	if guide.Name != "create_task" {
		t.Fatalf("接话人收到错误的说明 %q", guide.Name)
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
