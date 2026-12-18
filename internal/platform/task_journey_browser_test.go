package platform_test

import (
	"context"
	"encoding/json"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
)

func TestTaskJourneyBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_JOURNEY_E2E") != "1" {
		t.Skip("设置 AW_RUN_JOURNEY_E2E=1 运行任务联动检查")
	}
	f := newFixture(t)
	owner := f.member(t, "小林", domain.Permanent)
	next := f.member(t, "小王", domain.Permanent)
	setChatDefault(t, f, owner.ID, "default")
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Enabled: true, AllowPreparation: true, CoordinatorMemberID: owner.ID, DiscussionBudget: 4}, key("journey policy")); err != nil {
		t.Fatal(err)
	}
	var attempts, deliveries atomic.Int32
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
		call := func(name domain.ToolName, input any) error {
			_, err := f.s.CallMemberTool(ctx, who, domain.MemberCall{Name: name, Input: input, PayloadSHA256: key(string(name)).PayloadSHA256})
			if err != nil {
				t.Errorf("工具 %s: %v", name, err)
			}
			return err
		}
		var packet struct {
			Pending []domain.Message        `json:"pending"`
			Inputs  []contextpack.WorkInput `json:"work_inputs"`
		}
		if err := json.Unmarshal([]byte(req.Prompt), &packet); err != nil {
			return result, err
		}
		switch {
		case who.TaskID == "":
			if len(packet.Pending) == 1 && packet.Pending[0].Content == "请开始修复导出列顺序，必须兼容旧版 CSV" {
				err = call(domain.ToolCreateTask, domain.ToolCreateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "create"}, SourceMessageID: packet.Pending[0].ID, Title: "修复导出列顺序", RequirementQuote: "必须兼容旧版 CSV"})
			}
		case who.MemberID == owner.ID:
			switch attempts.Add(1) {
			case 1:
				result.State = domain.RunFailed
				result.Reason = "连接超时"
			case 2:
				err = call(domain.ToolProposeTaskDecision, domain.ToolProposeDecisionInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "ask"}, TaskID: who.TaskID, Question: "需要保留哪一列？"})
			default:
				tick := time.NewTicker(100 * time.Millisecond)
				defer tick.Stop()
				for {
					pending, e := f.s.PendingDecisions(ctx, f.scope, domain.PageQuery{})
					if e != nil {
						return result, e
					}
					if len(pending.Items) > 0 && pending.Items[0].Kind == domain.HandoverDecision {
						break
					}
					select {
					case <-ctx.Done():
						return result, ctx.Err()
					case <-tick.C:
					}
				}
			}
		case who.MemberID == next.ID:
			for _, in := range packet.Inputs {
				if err := call(domain.ToolConfirmWorkInput, domain.ToolConfirmWorkInputArgs{ToolWrite: domain.ToolWrite{IdempotencyKey: string(in.ID)}, WorkInputID: in.ID}); err != nil {
					return result, err
				}
			}
			if deliveries.Add(1) == 1 {
				result.Text = "已保留订单号并修复列顺序。"
			} else {
				result.Text = "已补上日期列。"
			}
		}
		finished := time.Now().UTC()
		result.FinishedAt = &finished
		return result, err
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	runChatBrowser(t, f.s, os.Getenv("AW_JOURNEY_EVIDENCE"), "task-journey")
}
