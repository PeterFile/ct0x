package platform_test

import (
	"os"
	"testing"

	"agentworkspace/internal/domain"
)

func TestTaskCreateBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_TASK_CREATE_E2E") != "1" {
		t.Skip("设置 AW_RUN_TASK_CREATE_E2E=1 运行新建任务检查")
	}
	f := newFixture(t)
	first := f.member(t, "小林", domain.Permanent)
	owner := f.member(t, "小周", domain.Permanent)
	setChatDefault(t, f, first.ID, "initial owner")
	const text = "周报的数字。\n逐条留存来源。"
	source := f.message(t, domain.MessageInput{Content: text, RecipientMemberIDs: []domain.ID{first.ID}}, key("original"))
	runChatBrowser(t, f.s, os.Getenv("AW_TASK_CREATE_EVIDENCE"), "task-create")
	tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 1 {
		t.Fatalf("任务数量 %+v %v", tasks, err)
	}
	task, err := f.s.Task(f.ctx, f.scope, tasks.Items[0].ID)
	if err != nil || task.Assignment == nil || task.Assignment.MemberID != owner.ID || task.Title != "核对周报" ||
		task.Description != text || task.Kind != domain.GeneralTask || task.OriginMessageID == source.Message.ID {
		t.Fatalf("任务范围、内容或负责人错误 %+v %v", task, err)
	}
	budget, err := f.s.Budgets(f.ctx)
	if err != nil || budget.Revision != 1 || len(budget.Limits) != 1 || budget.Limits[0].Scope != domain.TaskBudget ||
		budget.Limits[0].TargetID != task.ID || budget.Limits[0].LimitUSD != 0.125001 {
		t.Fatalf("任务消费上限不符 %+v %v", budget, err)
	}
	page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{SubareaID: &task.ID})
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, m := range page.Items {
		if m.SenderID == domain.LocalUser && m.SubareaID == task.ID && m.Content == task.Title+"\n"+text {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("子区开工消息数量 %d", count)
	}
}
