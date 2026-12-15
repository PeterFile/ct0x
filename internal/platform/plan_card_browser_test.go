package platform_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestPlanCardBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_PLAN_CARD_E2E") != "1" {
		t.Skip("设置 AW_RUN_PLAN_CARD_E2E=1 运行方案卡浏览器验证")
	}
	const discuss = "先讨论怎么整理导出说明。"
	work := fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: "整理导出说明", SpeakerNames: []string{"导出开发"}}
	launch := work
	launch.ObjectiveText = discuss
	f := newFixtureWithRouter(t, scriptedFixtureRoutes(map[string]fixtureRouteSpec{
		"你好": {Intent: routeproposal.Discuss}, discuss: work, "现在开工。": launch,
	}), "")
	owner := f.member(t, "导出开发", domain.Permanent)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.ReadOnlyCollab, Enabled: true, AllowPreparation: true, AllowAutoText: true}, key("text policy")); err != nil {
		t.Fatal(err)
	}
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		start := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &start}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return domain.ExecutionReceipt{}, err
		}
		text := "已按原要求整理导出说明。"
		if id.TaskID == "" {
			tasks, err := f.s.Tasks(ctx, f.scope, domain.PageQuery{})
			if err != nil || len(tasks.Items) != 0 {
				t.Errorf("讨论时创建了任务，任务数 %d，错误 %v", len(tasks.Items), err)
			}
			pending, err := f.s.PendingDecisions(ctx, f.scope, domain.PageQuery{})
			if err != nil || len(pending.Items) != 0 {
				t.Errorf("讨论中出现待办，数量 %d，错误 %v", len(pending.Items), err)
			}
			text = "可以一起讨论。"
			if strings.Contains(req.Prompt, discuss) {
				if !strings.Contains(req.SystemPrompt, "## 方案") {
					t.Error("普通讨论未提供可选的方案展示格式")
				}
				text = "## 方案\n\n建议保留现有 CSV 表头，避免影响旧版导入。\n\n1. 补充空文件示例。\n2. 说明日期列的 [格式约定](https://example.invalid/format)。"
			}
		}
		end := time.Now().UTC()
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Text: text, Process: process, AcceptedAt: &start, FinishedAt: &end}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	runChatBrowser(t, f.s, os.Getenv("AW_PLAN_CARD_EVIDENCE"), "plan-card")
	tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 1 || tasks.Items[0].AssigneeMemberID != owner.ID || !strings.Contains(tasks.Items[0].Description, discuss) {
		t.Fatalf("引用原要求明确开工后应只有负责人获派一次，任务数 %d，错误 %v", len(tasks.Items), err)
	}
}
