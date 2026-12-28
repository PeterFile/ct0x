package platform_test

import (
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestScheduleChannelWaitsForDependencyAndUsesConsumingTurn(t *testing.T) {
	f := collaborationSetup(t, false)
	first := f.next(t)
	child := createDependencyTask(t, f.fixture, "汇总本周明细", f.child.ID, f.task.ID)
	target := domain.ScheduleTarget{Kind: "subarea", ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID,
		TaskID: child.ID, MemberID: f.child.ID, Content: "按日期分别汇总"}
	p := f.schedule(t, target, domain.ScheduleRule{Kind: "interval", IntervalMinutes: 30})
	f.runSchedule(t, p, "waiting")
	var input domain.TaskWorkInput
	waitFor(t, func() bool {
		page, err := f.s.WorkInputs(f.ctx, f.scope, child.ID, domain.PageQuery{})
		if err != nil || len(page.Items) != 1 {
			return false
		}
		input = page.Items[0]
		return true
	})
	waiting := f.waitSchedule(t, p.ID, 1, domain.ScheduleRunning)
	if waiting.ChannelResult == nil || waiting.ChannelResult.MessageID != input.SourceMessageID || input.Status != "pending" {
		t.Fatal("未保留等候前置任务的原输入")
	}
	checkDependencyTask(t, f.fixture, child.ID, domain.TaskWaitingDependencies, 0)
	close(first.release)
	next := f.next(t)
	if next.identity.TaskID != child.ID || next.identity.AssignmentID != p.Target.AssignmentID ||
		!strings.Contains(next.request.Prompt, string(input.ID)) || !strings.Contains(next.request.Prompt, target.Content) {
		t.Fatal("前置任务完成后，负责人的首轮执行没有收到定时输入")
	}
	confirm := domain.ToolConfirmWorkInputArgs{ToolWrite: domain.ToolWrite{IdempotencyKey: "confirm"}, WorkInputID: input.ID}
	if _, err := f.s.CallMemberTool(f.ctx, next.identity, domain.MemberCall{Name: domain.ToolConfirmWorkInput, Input: confirm, PayloadSHA256: key("confirm").PayloadSHA256}); err != nil {
		t.Fatal(err)
	}
	close(next.release)
	done := f.waitSchedule(t, p.ID, 1, domain.ScheduleSucceeded)
	if done.ChannelResult == nil || done.ChannelResult.TurnID != next.identity.TurnID || done.ChannelResult.DeliveryID != waiting.ChannelResult.DeliveryID {
		t.Fatal("定时输入未关联实际消费轮次")
	}
	checkDependencyTask(t, f.fixture, child.ID, domain.TaskCompleted, 1)
}

func TestScheduleChannelDoesNotRetryExecutorSwitch(t *testing.T) {
	f := switchFixture(t, false)
	first := f.next(t)
	target := domain.ScheduleTarget{Kind: "subarea", ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID,
		TaskID: f.task.ID, MemberID: f.owner.ID, Content: "补充本周明细"}
	p := f.schedule(t, target, domain.ScheduleRule{Kind: "interval", IntervalMinutes: 30})
	change := requestSwitch(t, f, first, domain.SwitchWait)
	cfg := domain.BudgetConfig{Limits: []domain.BudgetLimit{{Scope: domain.TaskBudget, TargetID: f.task.ID, LimitUSD: 1}}, Rates: []domain.BudgetRate{}}
	if _, err := f.s.SaveBudgets(f.ctx, cfg, key("limit")); err != nil {
		t.Fatal(err)
	}
	blocked := failedSwitch(t, f, first)
	if blocked.RetryExecutorSwitch == nil || blocked.RetryExecutorSwitch.ID != change.ID {
		t.Fatal("切换失败后没有保留待用户重试的执行器")
	}
	cfg.Revision++
	cfg.Limits = []domain.BudgetLimit{}
	if _, err := f.s.SaveBudgets(f.ctx, cfg, key("unlock")); err != nil {
		t.Fatal(err)
	}
	f.runSchedule(t, p, "after-unlock")
	if failed := f.waitSchedule(t, p.ID, 1, domain.ScheduleFailed); failed.ChannelResult != nil {
		t.Fatal("预算恢复后，定时输入擅自重试了执行器切换")
	}
	current, err := f.s.Task(f.ctx, f.scope, f.task.ID)
	if err != nil || current.ActiveAttemptID != blocked.ActiveAttemptID || current.RetryExecutorSwitch == nil || current.RetryExecutorSwitch.ID != change.ID {
		t.Fatalf("定时工作改变了原重试授权 %v", err)
	}
	if inputs, err := f.s.WorkInputs(f.ctx, f.scope, f.task.ID, domain.PageQuery{}); err != nil || len(inputs.Items) != 0 {
		t.Fatalf("未获得重试授权时保存了新输入 %v", err)
	}
}
