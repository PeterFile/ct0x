package platform_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

type rootBudgetRun struct {
	id      domain.ExecutionIdentity
	request domain.RunRequest
	finish  chan string
}

func TestRootBudgetSharesDiscussionAndDelegation(t *testing.T) {
	for _, scenario := range []struct {
		name, reason string
		limit        int
	}{
		{"定向唤醒", "定向唤醒次数已达上限", 2},
		{"同一成员对", "这两位成员的互派次数已达上限", 8},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			f := newCSVFixture(t)
			owner := f.member(t, "导出开发", domain.Permanent)
			peer := f.member(t, "兼容验证", domain.Permanent)
			other := f.member(t, "历史版本维护", domain.Permanent)
			policy := domain.PolicyInput{Enabled: true, AllowPreparation: true,
				CoordinatorMemberID: owner.ID, MaxInviteHops: 2, DiscussionBudget: scenario.limit}
			if _, err := f.s.SavePolicy(f.ctx, f.scope, policy, csvKey("root budget policy")); err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{DefaultChatMemberID: &owner.ID}, csvKey("root budget default")); err != nil {
				t.Fatal(err)
			}
			ready := collectBudgetRuns(f)
			request := f.message(t, domain.MessageInput{Content: "请开始修复导出列顺序，必须兼容旧版 CSV"}, csvKey("root budget original")).Message
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			waitRun := func(member, task domain.ID) rootBudgetRun {
				t.Helper()
				timer := time.NewTimer(12 * time.Second)
				defer timer.Stop()
				for {
					select {
					case run := <-ready:
						if run.id.MemberID == member && run.id.TaskID == task {
							return run
						}
						run.finish <- "已收到"
					case <-timer.C:
						t.Fatalf("no provider run for member %s task %s", member, task)
					}
				}
			}
			askPeer := func(run rootBudgetRun, key, text string) {
				t.Helper()
				in := domain.ToolSendMessageInput{ToolWrite: domain.ToolWrite{IdempotencyKey: key}, Content: text, RecipientMemberIDs: []domain.ID{peer.ID}}
				reply, err := f.s.CallMemberTool(f.ctx, run.id, domain.MemberCall{Name: domain.ToolSendMessage, Input: in, PayloadSHA256: csvKey(key).PayloadSHA256})
				if err != nil {
					t.Fatal(err)
				}
				out := reply.(domain.MessageResult)
				if len(out.Deliveries) != 1 || out.Deliveries[0].RecipientMemberID != peer.ID {
					t.Fatalf("discussion did not wake the requested peer: %+v", out)
				}
			}
			chat := waitRun(owner.ID, "")
			askPeer(chat, "root budget ask peer", "请先说说旧版 CSV 的限制")

			in := domain.ToolCreateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "root budget task"},
				SourceMessageID: request.ID, Title: "修复旧版 CSV 导出列顺序", RequirementQuote: "必须兼容旧版 CSV"}
			response, err := f.s.CallMemberTool(f.ctx, chat.id, domain.MemberCall{Name: domain.ToolCreateTask, Input: in, PayloadSHA256: csvKey("root budget task").PayloadSHA256})
			if err != nil {
				t.Fatal(err)
			}
			task := response.(domain.MessageResult).Task
			if task == nil {
				t.Fatalf("the explicit request was not admitted: %+v", response)
			}
			chat.finish <- "已安排修复"
			work := waitRun(owner.ID, task.ID)
			budget := promptBudget(t, work.request)
			if budget == nil || budget.DirectedWakeupsLeft != scenario.limit-1 || budget.TaskDelegationsLeft == nil ||
				*budget.TaskDelegationsLeft != min(4, scenario.limit) {
				t.Fatalf("讨论只应消耗根消息唤醒次数，不占用任务委派次数 %v", budget)
			}
			delegate := func(recipient domain.ID, keyText, question string) domain.WorkDelegation {
				t.Helper()
				in := domain.ToolDelegateInput{ToolWrite: domain.ToolWrite{IdempotencyKey: keyText}, TaskID: task.ID,
					DelegationInput: domain.DelegationInput{DelegateMemberID: recipient, Question: question}}
				out, err := f.s.CallMemberTool(f.ctx, work.id,
					domain.MemberCall{Name: domain.ToolDelegateWork, Input: in, PayloadSHA256: csvKey(keyText).PayloadSHA256})
				if err != nil {
					t.Fatal(err)
				}
				return out.(domain.WorkDelegation)
			}
			if out := delegate(peer.ID, "root budget first delegation", "请核对列顺序"); out.ID == "" || out.Status != "active" {
				t.Fatalf("remaining budget did not start first delegation: %+v", out)
			}
			if out := delegate(peer.ID, "root budget second delegation", "请再核对旧表头"); out.ID != "" ||
				out.Status != "budget_exhausted" || !strings.Contains(out.Notice, scenario.reason) {
				t.Fatalf("second delegation was not stopped by the original discussion: %+v", out)
			}
			if out := delegate(other.ID, "root budget another recipient", "请切换人员继续核对"); out.ID != "" ||
				out.Status != "budget_exhausted" || !strings.Contains(out.Notice, scenario.reason) {
				t.Fatalf("a different recipient bypassed the exhausted root: %+v", out)
			}
			work.finish <- "已保留检查进度"

			messages, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{PageQuery: domain.PageQuery{Limit: 30}})
			if err != nil {
				t.Fatal(err)
			}
			var notices int
			for _, message := range messages.Items {
				if strings.Contains(message.Content, scenario.reason) {
					notices++
					if message.ReplyToMessageID != request.ID {
						t.Fatalf("stop notice did not refer to the original user message: %+v", message)
					}
				}
			}
			if notices != 1 {
				t.Fatalf("got %d durable stop notices, want one", notices)
			}
			delegations, err := f.s.Delegations(f.ctx, f.scope, task.ID, domain.PageQuery{Limit: 10})
			if err != nil || len(delegations.Items) != 1 {
				t.Fatalf("budget stop changed saved delegations: %+v %v", delegations, err)
			}

			f.message(t, domain.MessageInput{Content: "另问一个问题，旧导出器的文件名是什么"}, csvKey("root budget unrelated"))
			unrelated := waitRun(owner.ID, "")
			askPeer(unrelated, "ask peer about filename", "请说一下文件名")
			unrelated.finish <- "已另行讨论文件名"
		})
	}
}

func collectBudgetRuns(f csvFixture) chan rootBudgetRun {
	ready := make(chan rootBudgetRun, 8)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &csvProcess, AcceptedAt: &at}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return domain.ExecutionReceipt{}, err
		}
		run := rootBudgetRun{id: id, request: req, finish: make(chan string, 1)}
		select {
		case ready <- run:
		case <-ctx.Done():
			return domain.ExecutionReceipt{}, ctx.Err()
		}
		select {
		case text := <-run.finish:
			finished := time.Now().UTC()
			return domain.ExecutionReceipt{Process: csvProcess, Text: text, State: domain.RunSucceeded,
				AcceptedAt: &at, FinishedAt: &finished}, nil
		case <-ctx.Done():
			return domain.ExecutionReceipt{}, ctx.Err()
		}
	}
	return ready
}
