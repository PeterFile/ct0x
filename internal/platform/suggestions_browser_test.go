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

func TestSuggestionsBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_SUGGESTIONS_E2E") != "1" {
		t.Skip("设置 AW_RUN_SUGGESTIONS_E2E=1 验证只读巡检、建议去重和并发采纳")
	}
	root := directProjectRoot(t)
	file := filepath.Join(root, "stock.go")
	const content = "package stock\n\n// TODO: 检查负库存\nfunc canShip(count int) bool { return true }\n"
	if err := os.WriteFile(file, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	initial, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	f, driver, target := inspectionFixture(t, root)
	const secondRole = "复查出库记录"
	second, err := f.s.SaveBot(f.ctx, "", domain.BotInput{
		Name: "补货核对员", ProviderID: target.ProviderID, Model: &target.Model, Role: secondRole,
	}, key("second-bot"))
	if err != nil {
		t.Fatal(err)
	}
	other, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{BotID: second.ID}, key("second-member"))
	if err != nil {
		t.Fatal(err)
	}
	driver.inspect = func(ctx context.Context, req domain.InspectionModelRequest) (domain.InspectionModelReply, error) {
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
		if len(input.Sources) != 1 || input.Sources[0].Kind != "code" || !strings.Contains(input.Sources[0].Text, "检查负库存") {
			return domain.InspectionModelReply{}, errors.New("巡检未收到项目中唯一的代码待办")
		}
		if err := req.Bind(domain.ProviderEvent{}); err != nil {
			return domain.InspectionModelReply{}, err
		}
		if len(f.p.runs) != 0 {
			return domain.InspectionModelReply{}, errors.New("采纳前已执行任务")
		}
		reply := inspectionReply(req)
		reply.Proposals = []domain.InspectionProposal{{
			Source: input.Sources[0].Source, Title: "补齐库存校验", Reason: "库存为负时仍能继续出库，建议先校验库存再扣减。",
		}}
		if input.Role == secondRole {
			reply.Proposals[0].Title = "复查库存扣减"
			reply.Proposals[0].Reason = "再次检查负库存问题。"
		} else if driver.calls.Load() == 2 {
			return domain.InspectionModelReply{}, errors.New("第二次巡检未使用另一位 Bot 的身份")
		}
		return reply, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	runChatBrowser(t, f.s, os.Getenv("AW_SUGGESTIONS_E2E_EVIDENCE"), "suggestions")
	if driver.calls.Load() != 2 {
		t.Fatalf("应巡检两次，实际调用 %d 次", driver.calls.Load())
	}
	data, err := os.ReadFile(file)
	if err != nil || string(data) != content {
		t.Fatalf("巡检改变了源文件，错误 %v", err)
	}
	after, err := os.Stat(file)
	if err != nil || !os.SameFile(initial, after) || !initial.ModTime().Equal(after.ModTime()) {
		t.Fatalf("巡检重写了源文件，错误 %v", err)
	}
	request := nextRun(t, f.p)
	if request.ProviderID != target.ProviderID || request.Model != target.Model {
		t.Fatal("采纳后未使用原 Bot 的模型")
	}
	waitProviderRun(t, f, target.MemberID, domain.RunSucceeded)
	reopenFixture(t, &f)
	item := inspectionSuggestions(t, f, "", 1)[0]
	if item.Status != domain.SuggestionAccepted || item.SeenCount != 2 || item.BotID != target.BotID || item.MemberID != target.MemberID ||
		item.Title != "补齐库存校验" || item.TaskID == "" || len(item.History) != 1 || item.History[0].Action != "accept" {
		t.Fatal("两次巡检或并发采纳未指向同一建议")
	}
	discoveries, err := f.s.SuggestionDiscoveries(f.ctx, item.ID, domain.PageQuery{})
	if err != nil || len(discoveries.Items) != 2 || discoveries.Items[0].MemberID != other.ID ||
		discoveries.Items[1].MemberID != target.MemberID || discoveries.Items[1].InspectionID != item.FirstInspectionID {
		t.Fatalf("重启后没有保留两位 Bot 的发现记录，错误 %v", err)
	}
	tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 1 || tasks.Items[0].ID != item.TaskID || tasks.Items[0].AssigneeMemberID != target.MemberID {
		t.Fatalf("采纳未创建唯一指派给原 Bot 的任务，任务数 %d，错误 %v", len(tasks.Items), err)
	}
	runs, err := f.s.AgentRuns(f.ctx, f.scope, target.MemberID, domain.PageQuery{})
	if err != nil || len(runs.Items) != 1 || runs.Items[0].TaskID != item.TaskID || runs.Items[0].AcceptedAt == nil || len(f.p.runs) != 0 {
		t.Fatalf("原 Bot 应只接收一次该任务，运行数 %d，错误 %v", len(runs.Items), err)
	}
}
