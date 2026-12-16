package platform_test

import (
	"context"
	"encoding/json"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestSubareasBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_SUBAREAS_E2E") != "1" {
		t.Skip("设置 AW_RUN_SUBAREAS_E2E=1 运行子区浏览器验证")
	}
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), t.TempDir())
	owner := f.member(t, "小林", domain.Permanent)
	var rounds atomic.Int32
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		who, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return domain.ExecutionReceipt{}, err
		}
		if who.MemberID != owner.ID || who.TaskID == "" {
			t.Error("完工通知或答复唤醒了另一轮聊天")
		}
		text := "已整理周末样本。"
		round := rounds.Add(1)
		if round < 3 {
			text = ""
			ask := domain.ToolProposeDecisionInput{TaskID: who.TaskID}
			if round == 1 {
				ask.Question = "选择导出格式"
				ask.Options = []domain.DecisionOption{{Label: "CSV"}, {Label: "JSON"}}
			} else {
				var packet struct{ Pending []domain.Message }
				if err := json.Unmarshal([]byte(req.Prompt), &packet); err != nil || len(packet.Pending) != 1 || packet.Pending[0].Content != "JSON" {
					t.Error("负责人没有收到唯一的格式选择")
				}
				ask.Question = "纳入周末样本吗？"
				if err := json.Unmarshal([]byte(exportQuestions), &ask.Items); err != nil {
					return domain.ExecutionReceipt{}, err
				}
				ask.Items = ask.Items[:1]
			}
			ask.IdempotencyKey = ask.Question
			_, err = f.s.CallMemberTool(ctx, who, domain.MemberCall{Name: domain.ToolProposeTaskDecision,
				PayloadSHA256: key(ask.Question).PayloadSHA256, Input: ask})
			if err != nil {
				t.Error(err)
				return domain.ExecutionReceipt{}, err
			}
		}
		end := time.Now().UTC()
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &end, Text: text}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	runChatBrowser(t, f.s, os.Getenv("AW_SUBAREAS_EVIDENCE"), "subareas")
	tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 1 || tasks.Items[0].Status != domain.TaskCompleted || tasks.Items[0].AssigneeMemberID != owner.ID || rounds.Load() != 3 {
		t.Fatalf("小林应在原子区依次收到两次答复并完成，任务数 %d，轮次 %d，错误 %v", len(tasks.Items), rounds.Load(), err)
	}
}
