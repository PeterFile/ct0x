package platform_test

import (
	"net/http"
	"slices"
	"testing"

	"agentworkspace/internal/domain"
)

func TestTurnMemberCatalog(t *testing.T) {
	f := collaborationSetup(t, false)
	work := f.next(t)
	defer close(work.release)
	admin := teamChat(t, f, "请查一下进度")
	check := func(role string, run taskRun, allowed, hidden []string) {
		t.Helper()
		w := f.request("POST", domain.MemberMCPPath, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, "", run.request.MCPToken)
		got := response[struct {
			Result struct{ Tools []struct{ Name string } }
		}](t, w, http.StatusOK)
		var names []string
		for _, tool := range got.Result.Tools {
			names = append(names, tool.Name)
		}
		t.Logf("%s %v", role, names)
		for _, name := range append(allowed, "read_history") {
			if !slices.Contains(names, name) {
				t.Errorf("%s 缺少 %s", role, name)
			}
		}
		for _, name := range hidden {
			if slices.Contains(names, name) {
				t.Errorf("%s 暴露 %s", role, name)
			}
		}
		if slices.Contains(hidden, "create_task") {
			denied := f.tool(run, domain.MemberMCPPath, "create_task", `{"idempotency_key":"unauthorized","title":"核查明细"}`)
			problem := libraryToolPayload[domain.Problem](t, response[libraryRPCResult](t, denied, http.StatusOK), true)
			if problem.Code != domain.Forbidden {
				t.Errorf("%s 直接派工返回 %v", role, problem.Code)
			}
		}
		result := f.tool(run, domain.MemberMCPPath, "read_history", "{}")
		reply := response[libraryRPCResult](t, result, http.StatusOK)
		if reply.Result.IsError || len(reply.Result.Content) == 0 {
			t.Errorf("%s 无法检索历史", role)
		}
	}
	check("接话人", admin, []string{"channel_todos", "create_member", "create_task", "read_task_progress", "read_attachment"}, nil)
	check("负责人", work, []string{"delegate_work", "handback_work", "confirm_work_input", "propose_task_decision"}, []string{"create_task"})
	close(admin.release)
	f.waitForSettled(t, admin.identity.TurnID)
	f.message(t, domain.MessageInput{Content: "请点评这个思路", RecipientMemberIDs: []domain.ID{f.child.ID}}, key("guest"))
	guest := f.next(t)
	check("临时发言", guest, []string{"send_message"}, []string{"create_task"})
	close(guest.release)
	f.waitForSettled(t, guest.identity.TurnID)
	f.message(t, domain.MessageInput{SubareaID: f.task.ID, Content: "请评审目前的修改", RecipientMemberIDs: []domain.ID{f.coordinator.ID}}, key("invited-admin"))
	invited := f.next(t)
	if invited.identity.MemberID != f.coordinator.ID || invited.identity.TaskID != "" {
		t.Fatal("受邀成员以错误身份进入子区")
	}
	check("子区受邀接话人", invited, []string{"send_message"}, []string{"create_task"})
	close(invited.release)
	f.waitForSettled(t, invited.identity.TurnID)
}
