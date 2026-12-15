package platform_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestChannelTodos(t *testing.T) {
	f := collaborationSetup(t, false)
	work := f.next(t)
	chat := teamChat(t, f, "先记下整理文档，不开工")
	defer close(chat.release)
	add := `{"action":"add","title":"整理文档","idempotency_key":"later"}`
	call := func(input string) domain.ChannelTodo {
		t.Helper()
		return toolResponse[domain.ChannelTodo](t, f.tool(chat, domain.MemberMCPPath, "channel_todos", input))
	}
	item := call(add)
	if item.ID == "" || item.TaskID != "" || item.Done || item.Title != "整理文档" || call(add).ID != item.ID {
		t.Fatal("记录或重试待办错误")
	}
	if tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{}); err != nil || len(tasks.Items) != 1 {
		t.Fatal("记待办不应新建任务", err)
	}
	_, err := f.s.CallMemberTool(f.ctx, work.identity, domain.MemberCall{Name: domain.ToolChannelTodos, Input: domain.ToolChannelTodoInput{Action: "list"}})
	if !errors.Is(err, domain.Forbidden) {
		t.Fatal("工作轮不能维护频道待办", err)
	}
	update := fmt.Sprintf(`{"action":"update","todo_id":%q,"task_id":%q,"idempotency_key":"link"}`, item.ID, f.task.ID)
	if linked := call(update); linked.TaskID != f.task.ID || linked.Status != domain.TaskRunning || linked.Done {
		t.Fatal("没有显示关联子区的真实状态", linked)
	}
	close(work.release)
	waitFor(t, func() bool {
		tasks, err := f.s.ChannelTodos(f.ctx, f.scope, domain.PageQuery{})
		return err == nil && len(tasks.Items) == 1 && tasks.Items[0].Status == domain.TaskCompleted && tasks.Items[0].Done
	})
	list := toolResponse[domain.Page[domain.ChannelTodo]](t, f.tool(chat, domain.MemberMCPPath, "channel_todos", `{"action":"list"}`))
	if len(list.Items) != 1 || !list.Items[0].Done {
		t.Fatal(list)
	}
	path := strings.Split(f.path(), "/tasks/")[0] + "/todos"
	page := response[domain.Page[domain.ChannelTodo]](t, f.request("GET", path, "", "", ""), 200)
	if len(page.Items) != 1 || page.Items[0].ID != item.ID || !page.Items[0].Done {
		t.Fatal(page)
	}
	select {
	case <-f.running:
		t.Fatal("待办变化不应唤醒成员")
	default:
	}
}
