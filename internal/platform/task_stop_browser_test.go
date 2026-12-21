package platform_test

import (
	"os"
	"testing"

	"agentworkspace/internal/domain"
)

func TestTaskStopBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_TASK_STOP_E2E") != "1" {
		t.Skip("设置 AW_RUN_TASK_STOP_E2E=1 运行停止任务检查")
	}
	f := newFixture(t)
	owner := f.member(t, "小林", domain.Permanent)
	setChatDefault(t, f, owner.ID, "initial owner")
	task, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "核查附录", AssigneeMemberID: owner.ID}, key("source"))
	if err != nil {
		t.Fatal(err)
	}
	other, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "核查摘要"}, key("other"))
	if err != nil {
		t.Fatal(err)
	}
	runChatBrowser(t, f.s, os.Getenv("AW_TASK_STOP_EVIDENCE"), "task-stop")
	current, err := f.s.Task(f.ctx, f.scope, task.ID)
	if err != nil || current.Status != domain.TaskStopped || current.CancelReason != "等待来源确认" ||
		current.CancelledAt == nil || current.Startable {
		t.Fatalf("停止结果不符 %+v %v", current, err)
	}
	if current.Assignment != nil && current.Assignment.Status == domain.AssignmentActive ||
		current.Mandate != nil && current.Mandate.Status == domain.MandateActive {
		t.Fatal("停止后仍保留有效委托或分派")
	}
	unchanged, err := f.s.Task(f.ctx, f.scope, other.ID)
	if err != nil || unchanged.Status != domain.TaskQueued || unchanged.CancelReason != "" {
		t.Fatalf("误改其他任务 %+v %v", unchanged, err)
	}
}
