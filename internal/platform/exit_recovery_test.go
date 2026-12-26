package platform_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestInterruptedExecutionRecovery(t *testing.T) {
	t.Run("safe_delegate_notifies_the_owner_once", func(t *testing.T) {
		f := collaborationSetup(t, false)
		owner := f.next(t)
		run := f.p.run
		f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
			receipt, err := run(ctx, req, emit)
			if receipt.State == domain.RunUnknown {
				receipt.WriteEvidence = domain.WriteNoneConfirmed
			}
			return receipt, err
		}
		f.requestDelegation(t)
		delegate := f.next(t)
		close(owner.release)
		f.waitForSettled(t, owner.identity.TurnID)
		f.p.inspect.Store(domain.ProcessAbsent)
		delegate.outcome <- domain.RunUnknown
		reply := f.next(t)
		if reply.identity.MemberID != owner.identity.MemberID || reply.identity.TaskID != f.task.ID || reply.identity.TurnID == owner.identity.TurnID {
			t.Fatalf("失败结果没有送回原任务的负责人 %v", reply.identity.TurnID)
		}
		recovered, err := f.s.AgentRun(f.ctx, delegate.identity.TurnID)
		if err != nil || recovered.State != domain.RunFailedReconciled || recovered.Reconciliation == nil {
			t.Fatalf("委派退出没有核对记录 %v %v", recovered.State, err)
		}
		close(reply.release)
		f.waitForSettled(t, reply.identity.TurnID)
		reopenFixture(t, &f.fixture)
		if err := f.s.Start(f.ctx); err != nil {
			t.Fatal(err)
		}
		runs, err := f.s.AgentRuns(f.ctx, f.scope, f.child.ID, domain.PageQuery{})
		if err != nil || len(runs.Items) != 1 || runs.Items[0].State != domain.RunFailedReconciled {
			t.Fatalf("重启后已核对的委派状态异常 %v", err)
		}
	})
	for _, tc := range []struct {
		name          string
		task, safe    bool
		contradiction domain.LiveToolKind
		cropped       bool
	}{
		{name: "safe_task", task: true, safe: true},
		{name: "unverified_task", task: true},
		{name: "unverified_chat"},
		{name: "command_receipt_only", task: true, contradiction: domain.LiveCommand},
		{name: "connector_receipt_only", contradiction: domain.LiveConnector},
		{name: "cropped_receipt_only", task: true, cropped: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.serviceConfig.MaxActive = 1
			owner := f.member(t, "负责人", domain.Permanent)
			other := f.member(t, "独立成员", domain.Permanent)
			var calls atomic.Int32
			f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
				at := time.Now().UTC()
				r := domain.ExecutionReceipt{Process: process, State: domain.RunUnknown, AcceptedAt: &at, NativeSessionID: "first"}
				if calls.Add(1) > 1 {
					r.State, r.NativeSessionID, r.FinishedAt, r.Text = domain.RunSucceeded, "next", &at, "独立任务已完成"
				} else if tc.safe || tc.cropped || tc.contradiction != "" {
					r.WriteEvidence = domain.WriteNoneConfirmed
					r.ToolsCropped = tc.cropped
					if tc.contradiction != "" {
						r.Tools = []domain.LiveToolActivity{{Kind: tc.contradiction, State: domain.LiveToolSucceeded}}
					}
				}
				return r, emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: r.NativeSessionID})
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			if tc.task {
				if _, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "检查交接记录", Requirement: "验证结果", AssigneeMemberID: owner.ID}, key("check")); err != nil {
					t.Fatal(err)
				}
			} else {
				f.message(t, domain.MessageInput{Content: "查询", RecipientMemberIDs: []domain.ID{owner.ID}}, key("chat"))
			}
			first := waitProviderRun(t, f, owner.ID, domain.RunUnknown)
			reopenFixture(t, &f)
			f.p.inspect.Store(domain.ProcessAbsent)
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			f.message(t, domain.MessageInput{Content: "独立操作", RecipientMemberIDs: []domain.ID{other.ID}}, key("other"))
			waitProviderRun(t, f, other.ID, domain.RunSucceeded)
			updated, err := f.s.AgentRun(f.ctx, first.ID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.safe {
				if updated.State != domain.RunFailedReconciled || updated.Reconciliation == nil || updated.Attempt == nil || updated.Attempt.State != updated.State {
					t.Fatalf("无写入证明没有同步到任务和对账记录，状态 %s", updated.State)
				}
			} else if updated.State != domain.RunUnknown || updated.Reconciliation != nil {
				t.Fatalf("进程退出不能证明外部无写入，实际 %s", updated.State)
			}
			if calls.Load() != 2 {
				t.Fatalf("运行发生重放，共 %d 次", calls.Load())
			}
		})
	}
}
