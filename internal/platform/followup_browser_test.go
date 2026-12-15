package platform_test

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
)

func TestFollowupBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_SUBAREAS_E2E") != "1" {
		t.Skip("设置 AW_RUN_SUBAREAS_E2E=1 运行完工后续做浏览器验证")
	}
	f := newFixture(t)
	admin := f.member(t, "小周", domain.Permanent)
	owner := f.member(t, "小李", domain.Permanent)
	other := f.member(t, "小陈", domain.Permanent)
	setChatDefault(t, f, admin.ID, "default")
	var rounds atomic.Int32
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		result := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at}
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
			return result, err
		}
		who, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return result, err
		}
		var packet struct {
			Inputs []contextpack.WorkInput `json:"work_inputs"`
		}
		if err := json.Unmarshal([]byte(req.Prompt), &packet); err != nil {
			return result, err
		}
		switch rounds.Add(1) {
		case 1:
			if who.MemberID != owner.ID || who.TaskID == "" || !strings.Contains(req.Prompt, "导出字段") {
				t.Error("原工作没有交给指定负责人")
			}
			result.Text = "已按本地时间导出。"
		case 2:
			if who.MemberID != owner.ID || who.TaskID != "" || !strings.Contains(req.Prompt, "修改前的行为是什么") {
				t.Error("追问误派工或更换了负责人")
			}
			result.Text = "之前使用本地时间。"
		case 3:
			if who.MemberID != owner.ID || who.TaskID == "" || len(packet.Inputs) != 1 || !strings.Contains(req.Prompt, "给日期列加上时区") {
				t.Error("原负责人没有收到唯一的追加")
				return result, domain.Invalid
			}
			input := domain.ToolConfirmWorkInputArgs{ToolWrite: domain.ToolWrite{IdempotencyKey: "confirm"}, WorkInputID: packet.Inputs[0].ID}
			if _, err := f.s.CallMemberTool(ctx, who, domain.MemberCall{Name: domain.ToolConfirmWorkInput, Input: input, PayloadSHA256: key("confirm").PayloadSHA256}); err != nil {
				return result, err
			}
			result.Text = "已为日期列标出时区。"
		case 4:
			if who.MemberID != other.ID || who.TaskID == "" || len(packet.Inputs) != 0 || !strings.Contains(req.Prompt, "导出字段") || !strings.Contains(req.Prompt, "月底统计") {
				t.Error("新子区未由独立负责人接收目标和引用")
			}
			result.Text = "已独立汇总订单。"
		default:
			t.Error("额外启动了执行或默认接话人")
			return result, domain.Invalid
		}
		end := time.Now().UTC()
		result.FinishedAt = &end
		return result, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	runChatBrowser(t, f.s, os.Getenv("AW_SUBAREAS_EVIDENCE"), "followup")
	tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 2 || rounds.Load() != 4 {
		t.Fatalf("应只有两个子区、四轮回复，实际子区 %d，轮次 %d，错误 %v", len(tasks.Items), rounds.Load(), err)
	}
	owners := map[string]domain.ID{"导出字段": owner.ID, "月底统计": other.ID}
	for _, task := range tasks.Items {
		if task.Status != domain.TaskCompleted || task.AssigneeMemberID != owners[task.Title] {
			t.Fatalf("子区负责人或完成状态改变 %s", task.Title)
		}
		delete(owners, task.Title)
		inputs, err := f.s.WorkInputs(f.ctx, f.scope, task.ID, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		if task.Title == "导出字段" {
			if len(inputs.Items) != 1 || inputs.Items[0].Content != "继续修改导出字段，给日期列加上时区" {
				t.Fatal("用户追问或负责人离开后的消息触发了工作")
			}
		} else if len(inputs.Items) != 0 {
			t.Fatal("新子区错误复用了原任务的追加")
		}
	}
}
