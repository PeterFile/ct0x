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

func TestSubareaCollaborationBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_SUBAREAS_E2E") != "1" {
		t.Skip("设置 AW_RUN_SUBAREAS_E2E=1 运行子区协作浏览器验证")
	}
	f := newFixture(t)
	admin := f.member(t, "小周", domain.Permanent)
	owner := f.member(t, "小李", domain.Permanent)
	guest := f.member(t, "小陈", domain.Permanent)
	other := f.member(t, "小王", domain.Permanent)
	setChatDefault(t, f, admin.ID, "default")
	review := make(chan struct{}, 1)
	var workRounds atomic.Int32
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
			Pending []domain.Message        `json:"pending"`
			Tasks   []contextpack.TaskCard  `json:"task_board"`
			Inputs  []contextpack.WorkInput `json:"work_inputs"`
		}
		if err := json.Unmarshal([]byte(req.Prompt), &packet); err != nil {
			return result, err
		}
		call := func(name domain.ToolName, input any) error {
			_, err := f.s.CallMemberTool(ctx, who, domain.MemberCall{Name: name, Input: input, PayloadSHA256: key(string(name)).PayloadSHA256})
			if err != nil {
				t.Errorf("协作工具 %s 调用失败 %v", name, err)
			}
			return err
		}
		switch who.MemberID {
		case owner.ID:
			if who.TaskID == "" {
				t.Error("给负责人的追加被路由为普通聊天")
			}
			if workRounds.Add(1) == 1 {
				select {
				case <-ctx.Done():
					return result, ctx.Err()
				case <-review:
				}
				break
			}
			if !strings.Contains(req.Prompt, "请沿用旧版列顺序。") || !strings.Contains(req.Prompt, "日期统一采用 UTC") || !strings.Contains(req.Prompt, "保留金额列并显示两位小数") || len(packet.Inputs) != 2 {
				t.Errorf("恢复后负责人未收到纠偏及两项追加，待处理数 %d", len(packet.Inputs))
			}
			for _, in := range packet.Inputs {
				if err := call(domain.ToolConfirmWorkInput, domain.ToolConfirmWorkInputArgs{
					ToolWrite: domain.ToolWrite{IdempotencyKey: string(in.ID)}, WorkInputID: in.ID,
				}); err != nil {
					return result, err
				}
			}
			result.Text = "已按原列顺序导出 UTC 日期和金额。"
		case admin.ID:
			if len(packet.Pending) != 1 || who.TaskID != "" {
				t.Error("接话人意外收到其他工作")
				return result, domain.Invalid
			}
			message := packet.Pending[0]
			if message.Content == "日期统一采用 UTC" {
				result.Text = "已记下这条规则。"
				break
			}
			if len(packet.Tasks) != 1 || packet.Tasks[0].OwnerID != owner.ID || packet.Tasks[0].Status != domain.TaskRunning {
				t.Error("接话人看不到正在执行的子区")
				return result, domain.NotFound
			}
			task := packet.Tasks[0].ID
			if err := call(domain.ToolChannelTodos, domain.ToolChannelTodoInput{Action: "add", Title: "核对订单导出", TaskID: task, IdempotencyKey: "track"}); err != nil {
				return result, err
			}
			if err := call(domain.ToolCoordinateTask, domain.ToolCoordinateTaskInput{
				ToolWrite: domain.ToolWrite{IdempotencyKey: "correct"}, Action: "pause", TaskID: task, SourceMessageID: message.ID, Correction: "请沿用旧版列顺序。",
			}); err != nil {
				return result, err
			}
			result.Text = "已记入待办，已请求暂停。"
		case guest.ID:
			if who.TaskID != "" || len(packet.Pending) != 1 || !strings.Contains(packet.Pending[0].Content, "Review") || packet.Pending[0].SubareaID == "" {
				t.Error("临时评审错误地接手了工作或丢失原话")
			}
			review <- struct{}{}
			result.Text = "建议保留金额列。"
		case other.ID:
			if err := call(domain.ToolProposeTaskDecision, domain.ToolProposeDecisionInput{
				ToolWrite: domain.ToolWrite{IdempotencyKey: "period"}, TaskID: who.TaskID, Question: "使用哪个统计周期？",
			}); err != nil {
				return result, err
			}
		}
		end := time.Now().UTC()
		result.FinishedAt = &end
		return result, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	runChatBrowser(t, f.s, os.Getenv("AW_SUBAREAS_EVIDENCE"), "subarea-collaboration")
	tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 2 {
		t.Fatalf("应只有两个子区 %v", err)
	}
	for _, task := range tasks.Items {
		inputs, err := f.s.WorkInputs(f.ctx, f.scope, task.ID, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		if task.Title == "月度统计" {
			if task.AssigneeMemberID != other.ID || task.Status != domain.TaskWaitingAnswer || len(inputs.Items) != 0 {
				t.Fatal("未选中的子区收到追加或被恢复")
			}
			continue
		}
		if task.AssigneeMemberID != owner.ID || task.Status != domain.TaskCompleted || len(inputs.Items) != 2 {
			t.Fatal("临时评审改变负责人、追加重复或未完成")
		}
		for _, input := range inputs.Items {
			if input.WorkerMemberID != owner.ID || input.Status != "consumed" {
				t.Fatal("补充没有由原负责人处理")
			}
		}
	}
	for member, want := range map[domain.ID]int{admin.ID: 2, guest.ID: 1, other.ID: 1, owner.ID: 2} {
		runs, err := f.s.AgentRuns(f.ctx, f.scope, member, domain.PageQuery{})
		if err != nil || len(runs.Items) != want {
			t.Errorf("成员 %s 应运行 %d 次，实际 %d 次 %v", member, want, len(runs.Items), err)
		}
	}
}
