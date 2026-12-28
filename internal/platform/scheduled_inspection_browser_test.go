package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestScheduledInspectionBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_SCHEDULED_INSPECTION_E2E") != "1" {
		t.Skip("设置 AW_RUN_SCHEDULED_INSPECTION_E2E=1 验证定时巡检和执行历史")
	}
	root := directProjectRoot(t)
	file := filepath.Join(root, "stock.go")
	const content = "package stock\n\n// TODO 检查负库存\nfunc canShip(count int) bool { return true }\n"
	if err := os.WriteFile(file, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	initial, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	f, driver, target := inspectionFixture(t, root)
	const secondRole = "复核库存下限"
	second, err := f.s.SaveBot(f.ctx, "", domain.BotInput{
		Name: "库存复核员", ProviderID: target.ProviderID, Model: &target.Model, Role: secondRole,
	}, key("second-bot"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{BotID: second.ID}, key("second-member")); err != nil {
		t.Fatal(err)
	}
	before, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
	if err != nil {
		t.Fatal(err)
	}
	driver.inspect = func(_ context.Context, req domain.InspectionModelRequest) (domain.InspectionModelReply, error) {
		var input struct {
			Role    string `json:"bot_role"`
			Sources []struct {
				Source int
				Kind   string
				Text   string
			}
		}
		if err := json.Unmarshal([]byte(req.Prompt), &input); err != nil {
			return domain.InspectionModelReply{}, err
		}
		if len(input.Sources) != 1 || input.Sources[0].Kind != "code" || !strings.Contains(input.Sources[0].Text, "检查负库存") ||
			(input.Role == secondRole) != (driver.calls.Load() == 2) {
			return domain.InspectionModelReply{}, errors.New("巡检项目或 Bot 与计划不符")
		}
		if err := req.Bind(domain.ProviderEvent{}); err != nil {
			return domain.InspectionModelReply{}, err
		}
		reply := inspectionReply(req)
		title := "补齐库存校验"
		if input.Role == secondRole {
			title = "复核出库下限"
		}
		reply.Proposals = []domain.InspectionProposal{{
			Source: input.Sources[0].Source, Title: title, Reason: "出库前需确认库存不为负数。",
		}}
		return reply, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	runChatBrowser(t, f.s, os.Getenv("AW_SCHEDULED_INSPECTION_EVIDENCE"), "scheduled-inspection")
	if driver.calls.Load() != 2 || len(f.p.runs) != 0 {
		t.Fatalf("应只有两次巡检，实际巡检 %d 次，执行任务或聊天 %d 次", driver.calls.Load(), len(f.p.runs))
	}
	data, err := os.ReadFile(file)
	if err != nil || string(data) != content {
		t.Fatalf("巡检更改了源文件，错误 %v", err)
	}
	after, err := os.Stat(file)
	if err != nil || !os.SameFile(initial, after) || !initial.ModTime().Equal(after.ModTime()) {
		t.Fatalf("巡检重写了源文件，错误 %v", err)
	}
	if history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{}); err != nil || len(history.Items) != len(before.Items) {
		t.Fatalf("巡检改变了聊天，错误 %v", err)
	}
	if tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{}); err != nil || len(tasks.Items) != 0 {
		t.Fatalf("巡检创建了任务，错误 %v", err)
	}
	item := inspectionSuggestions(t, f, domain.SuggestionDeferred, 1)[0]
	if item.BotID != target.BotID || item.SeenCount != 2 || item.TaskID != "" || item.Unavailable == "" || item.Evidence.Path != "" {
		t.Fatal("重复巡检覆盖原提议者、丢失延后记录或在重新确认前暴露依据")
	}
	plans, err := f.s.Schedules(f.ctx, domain.PageQuery{})
	if err != nil || len(plans.Items) != 2 {
		t.Fatalf("应有两份巡检计划，错误 %v", err)
	}
	for _, plan := range plans.Items {
		runs, err := f.s.ScheduleRuns(f.ctx, plan.ID, domain.PageQuery{})
		if err != nil || len(runs.Items) != 1 || runs.Items[0].State != domain.ScheduleSucceeded ||
			runs.Items[0].InspectionID == "" || runs.Items[0].Trigger != "manual" || runs.Items[0].MessageID != "" {
			t.Fatalf("计划未关联到唯一一次手动巡检，错误 %v", err)
		}
		report, err := f.s.InspectionReport(f.ctx, runs.Items[0].InspectionID)
		if err != nil || report.Inspection.GrantID != plan.Target.GrantID || report.Inspection.BotID != plan.Target.BotID ||
			len(report.Suggestions) != 1 || report.Suggestions[0].ID != item.ID {
			t.Fatalf("历史未指向本次巡检和去重后的建议，错误 %v", err)
		}
		switch plan.Target.BotID {
		case target.BotID:
			if plan.State != domain.SchedulePaused || plan.Target.GrantID != item.OriginalGrantID || report.Inspection.Added != 1 {
				t.Fatal("重新授权替换了旧计划的授权或恢复了旧计划")
			}
		case second.ID:
			if plan.State != domain.ScheduleActive || report.Inspection.Added != 0 {
				t.Fatal("重复发现新增了建议或撤销其他授权影响了本计划")
			}
		default:
			t.Fatal("巡检计划使用了其他 Bot")
		}
	}
}
