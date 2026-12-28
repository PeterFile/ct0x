package platform_test

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
)

func TestScheduledChannelsBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_SCHEDULED_CHANNELS_E2E") != "1" {
		t.Skip("设置 AW_RUN_SCHEDULED_CHANNELS_E2E=1 验证定时频道和任务子区的执行与回跳")
	}
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), t.TempDir())
	coordinator := f.member(t, "夏青", domain.Permanent)
	owner := f.member(t, "阮楠", domain.Permanent)
	reviewer := f.member(t, "白露", domain.Permanent)
	bot := f.documentBot(t, "林星")
	setChatDefault(t, f, coordinator.ID, "default")
	task, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "核查导出格式", AssigneeMemberID: owner.ID}, key("format"))
	if err != nil {
		t.Fatal(err)
	}
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		out := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at}
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
			return out, err
		}
		who, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return out, err
		}
		switch {
		case who.TaskID == task.ID && who.MemberID == owner.ID:
			var packet struct {
				Inputs []contextpack.WorkInput `json:"work_inputs"`
			}
			if err := json.Unmarshal([]byte(req.Prompt), &packet); err != nil {
				return out, err
			}
			if len(packet.Inputs) == 0 {
				tick := time.NewTicker(100 * time.Millisecond)
				defer tick.Stop()
				for {
					inputs, err := f.s.WorkInputs(ctx, f.scope, task.ID, domain.PageQuery{})
					if err != nil {
						return out, err
					}
					if len(inputs.Items) > 0 {
						break
					}
					select {
					case <-tick.C:
					case <-ctx.Done():
						return out, ctx.Err()
					}
				}
				out.Text = "已核查基础列。"
				break
			}
			if len(packet.Inputs) != 1 || !strings.Contains(req.Prompt, "请核查日期列的时区") {
				t.Error("原负责人没有收到唯一的定时追加")
				return out, domain.Invalid
			}
			input := domain.ToolConfirmWorkInputArgs{ToolWrite: domain.ToolWrite{IdempotencyKey: "confirm"}, WorkInputID: packet.Inputs[0].ID}
			if _, err := f.s.CallMemberTool(ctx, who, domain.MemberCall{Name: domain.ToolConfirmWorkInput, Input: input, PayloadSHA256: key("confirm").PayloadSHA256}); err != nil {
				return out, err
			}
			out.Text = "日期列统一使用北京时间。"
		case who.TaskID != "" && who.MemberID == reviewer.ID && strings.Contains(req.Prompt, "汇总本周订单"):
			out.Text = "本周订单已汇总。"
		case who.TaskID == "" && who.MemberID == reviewer.ID && strings.Contains(req.Prompt, "核对月度发票"):
			out.Text = "月度发票数量一致。"
		case who.TaskID == "" && who.ChannelID != f.scope.ChannelID && strings.Contains(req.Prompt, "整理本周简报"):
			out.Text = "本周简报已整理。"
		default:
			t.Error("定时工作投递到其他成员、频道或子区")
			return out, domain.Invalid
		}
		done := time.Now().UTC()
		out.FinishedAt = &done
		return out, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	runChatBrowser(t, f.s, os.Getenv("AW_SCHEDULED_CHANNELS_EVIDENCE"), "scheduled-channels")
	plans, err := f.s.Schedules(f.ctx, domain.PageQuery{})
	if err != nil || len(plans.Items) != 4 || len(f.p.runs) != 7 {
		t.Fatalf("计划数 %d，执行轮数 %d，错误 %v", len(plans.Items), len(f.p.runs), err)
	}
	for _, plan := range plans.Items {
		runs, err := f.s.ScheduleRuns(f.ctx, plan.ID, domain.PageQuery{})
		if err != nil || len(runs.Items) == 0 {
			t.Fatalf("缺少执行历史，错误 %v", err)
		}
		for _, run := range runs.Items {
			r := run.ChannelResult
			if run.State != domain.ScheduleSucceeded || run.Trigger != "manual" || r == nil ||
				r.ProjectID != f.scope.ProjectID || r.MessageID == "" || r.DeliveryID == "" || r.ReplyMessageID == "" || r.TurnID == "" {
				t.Fatalf("%s 未保留本次执行和回复，状态 %s", plan.Title, run.State)
			}
			switch plan.Target.Kind {
			case "channel":
				if len(runs.Items) != 1 || r.Scope != f.scope || r.TaskID != "" || r.MemberID != reviewer.ID {
					t.Error("已有频道未保留指定的非默认收件人")
				}
			case "subarea":
				if len(runs.Items) != 1 || r.Scope != f.scope || r.TaskID != task.ID || r.MemberID != owner.ID || plan.Target.AssignmentID == "" {
					t.Error("未追加给原任务的负责人")
				}
			case "new_subarea":
				if len(runs.Items) != 2 || r.Scope != f.scope || r.TaskID == "" || r.TaskID == task.ID || r.MemberID != reviewer.ID {
					t.Error("新子区未指派给所选负责人")
				}
			case "new_channel":
				members, err := f.s.Members(f.ctx, r.Scope, domain.PageQuery{})
				if err != nil || len(runs.Items) != 2 || r.ChannelID == f.scope.ChannelID || r.TaskID != "" ||
					len(members.Items) != 1 || members.Items[0].BotID != bot || members.Items[0].ID != r.MemberID {
					t.Error("新频道未交给所选 Bot")
				}
			default:
				t.Error("意外的定时工作目标")
			}
		}
		if len(runs.Items) == 2 {
			first, second := runs.Items[0].ChannelResult, runs.Items[1].ChannelResult
			if first.Scope == second.Scope && first.TaskID == second.TaskID {
				t.Error("两次执行使用了同一位置")
			}
		}
	}
}
