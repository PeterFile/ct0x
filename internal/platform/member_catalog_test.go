package platform_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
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
		if prompt := run.request.SystemPrompt; strings.Count(prompt, "read_tool_guide") != 1 || !strings.Contains(prompt, `{"name":"`) {
			t.Errorf("%s 缺少按工具名读取说明的指引或指引重复", role)
		}
		w := f.request("POST", domain.MemberMCPPath, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, "", run.request.MCPToken)
		got := response[struct {
			Result struct {
				Tools []struct{ Name string }
			}
		}](t, w, http.StatusOK)
		var names []string
		for _, tool := range got.Result.Tools {
			names = append(names, tool.Name)
			if !slices.Contains([]string{"confirm_work_input", "delegate_work", "handback_work"}, tool.Name) {
				continue
			}
			args := fmt.Sprintf(`{"name":%q}`, tool.Name)
			guide := toolResponse[struct{ Description string }](t, f.tool(run, domain.MemberMCPPath, "read_tool_guide", args))
			switch tool.Name {
			case "confirm_work_input":
				if !strings.Contains(guide.Description, "only after completing") || !strings.Contains(guide.Description, "work_input_id") {
					t.Errorf("确认工具应说明处理完单项输入后再确认，实际为 %q", guide.Description)
				}
			case "delegate_work":
				if !strings.Contains(guide.Description, "does not share your working directory") {
					t.Errorf("委派工具应说明受托成员不共享工作目录，实际为 %q", guide.Description)
				}
			case "handback_work":
				if !strings.Contains(guide.Description, "include the current delegation_id") || !strings.Contains(guide.Description, "owners omit") {
					t.Errorf("交回工具应区分受托成员和负责人的委派编号要求，实际为 %q", guide.Description)
				}
			}
		}
		t.Logf("%s %v", role, names)
		if (run.request.OpenQuestion != nil) != slices.Contains(names, "propose_task_decision") {
			t.Errorf("%s 原生提问能力与本轮实际提问权限不一致", role)
		}
		for _, name := range append(allowed, "read_history", "read_tool_guide") {
			if !slices.Contains(names, name) {
				t.Errorf("%s 缺少 %s", role, name)
			}
		}
		for _, name := range append(hidden, "list_workspace_directory", "write_workspace_file", "edit_workspace_file", "rename_workspace_file", "delete_workspace_file", "read_workspace_file") {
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
	check("接话人", admin, []string{"channel_todos", "coordinate_task", "create_member", "create_task", "read_task_progress", "read_attachment"}, []string{"delegate_work", "handback_work", "confirm_work_input", "search_skills", "load_skill", "create_skill_draft"})
	check("负责人", work, []string{"delegate_work", "handback_work", "confirm_work_input", "propose_task_decision", "search_skills", "load_skill", "create_skill_draft"}, []string{"create_member", "create_task"})
	ownerPrompt := work.request.SystemPrompt + readTurn(t, work.request).Instructions
	if !strings.Contains(work.request.SystemPrompt, "You own this task") || !strings.Contains(ownerPrompt, "work_inputs") ||
		strings.Contains(ownerPrompt, "original project directory") || strings.Contains(ownerPrompt, "原目录") {
		t.Error("无目录任务应交代补充要求的处理职责，不能要求核对原目录")
	}
	for _, duty := range []string{"confirmation tool", "only after completing", "verify", "user's language", "after delegating",
		"all reports arrive", "any delegation fails", string(f.coordinator.ID), "task ID", "role you need"} {
		if !strings.Contains(ownerPrompt, duty) {
			t.Errorf("负责人缺少职责说明 %q", duty)
		}
	}
	for _, name := range []string{"confirm_work_input", "delegate_work", "send_message", "propose_task_decision"} {
		if strings.Contains(ownerPrompt, name) || strings.Count(work.request.Prompt, `"`+name+`"`) != 1 {
			t.Errorf("工具 %s 应仅在本轮名单中出现一次", name)
		}
	}
	close(admin.release)
	f.waitForSettled(t, admin.identity.TurnID)
	f.message(t, domain.MessageInput{Content: "请点评这个思路", RecipientMemberIDs: []domain.ID{f.child.ID}}, key("guest"))
	guest := f.next(t)
	check("临时发言", guest, []string{"send_message", "search_skills", "load_skill", "create_skill_draft"}, []string{"create_member", "create_task", "delegate_work", "handback_work", "confirm_work_input"})
	close(guest.release)
	f.waitForSettled(t, guest.identity.TurnID)
	f.message(t, domain.MessageInput{SubareaID: f.task.ID, Content: "请评审目前的修改", RecipientMemberIDs: []domain.ID{f.coordinator.ID}}, key("invited-admin"))
	invited := f.next(t)
	if invited.identity.MemberID != f.coordinator.ID || invited.identity.TaskID != "" {
		t.Fatal("受邀成员以错误身份进入子区")
	}
	check("子区受邀接话人", invited, []string{"send_message"}, []string{"create_member", "create_task", "channel_todos", "coordinate_task", "propose_task_decision", "create_skill_draft"})
	close(invited.release)
	f.waitForSettled(t, invited.identity.TurnID)
	f.message(t, domain.MessageInput{SubareaID: f.task.ID, Content: "现在进度怎么样了？"}, key("owner-status"))
	discussion := f.next(t)
	if discussion.identity.MemberID != f.owner.ID || discussion.identity.TaskID != "" {
		t.Fatal("查询进度应由原负责人回答")
	}
	check("子区负责人讨论", discussion, []string{"coordinate_task", "read_task_progress"}, []string{"create_member", "create_task", "channel_todos", "delegate_work", "handback_work"})
	close(discussion.release)
	f.waitForSettled(t, discussion.identity.TurnID)
	f.requestDelegation(t)
	helper := f.next(t)
	defer close(helper.release)
	check("后台协作", helper, []string{"handback_work"}, []string{"propose_task_decision", "send_message", "create_member", "confirm_work_input", "create_task"})
	instruction, _, _ := strings.Cut(helper.request.Prompt, "\n")
	if prompt := helper.request.SystemPrompt; !strings.Contains(prompt, "delegated question") || strings.Contains(prompt, "native CLI") ||
		strings.Contains(prompt, "working copy") || strings.Contains(prompt, "原生 CLI") || strings.Contains(prompt, "工作副本") ||
		strings.Contains(prompt, "confirm_work_input") || strings.Contains(prompt+instruction, "handback_work") ||
		!strings.Contains(instruction, "conclusion") || !strings.Contains(instruction, "evidence") ||
		!strings.Contains(instruction, "delegator") || strings.Count(prompt+instruction, "handback tool") != 1 ||
		strings.Count(helper.request.Prompt, `"handback_work"`) != 1 {
		t.Errorf("受托成员应只收到委派职责和一次交回指引，实际系统提示为 %q", prompt)
	}
	args := fmt.Sprintf(`{"idempotency_key":"forbidden","task_id":%q,"question":"请确认"}`, f.task.ID)
	if got := libraryToolPayload[domain.Problem](t, response[libraryRPCResult](t, f.tool(helper, domain.MemberMCPPath, "propose_task_decision", args), http.StatusOK), true); got.Code != domain.Forbidden {
		t.Fatalf("受托成员可以越权提问 %s", got.Code)
	}
}

func TestEditPreservesToolScope(t *testing.T) {
	f := newFixture(t)
	profile, err := f.s.SaveProfile(f.ctx, "", domain.ProfileInput{Name: "复核", Role: "校对", ProviderID: "test", Tools: []domain.ToolName{domain.ToolReadAttachment}}, key("preset"))
	if err != nil {
		t.Fatal(err)
	}
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{ProfileID: profile.ID}, key("from preset"))
	if err != nil || !slices.Equal(member.Tools, profile.Tools) {
		t.Fatalf("成员没有继承预设限制 %v %v", member.Tools, err)
	}
	updated, err := f.s.SaveProfile(f.ctx, profile.ID, domain.ProfileInput{Name: "复核二", Role: "校对", ProviderID: "test"}, key("rename preset"))
	if err != nil || !slices.Equal(updated.Tools, profile.Tools) {
		t.Fatalf("编辑预设丢失限制 %v %v", updated.Tools, err)
	}
	restricted := []domain.ToolName{domain.ToolReadHistory}
	if _, err := f.s.SaveMember(f.ctx, f.scope, member.ID, domain.MemberInput{Tools: restricted}, key("restrict")); err != nil {
		t.Fatal(err)
	}
	edited, err := f.s.SaveMember(f.ctx, f.scope, member.ID, domain.MemberInput{Name: "文案复核"}, key("rename"))
	if err != nil || !slices.Equal(edited.Tools, restricted) {
		t.Fatalf("编辑成员覆盖已有权限 %v %v", edited.Tools, err)
	}
}
