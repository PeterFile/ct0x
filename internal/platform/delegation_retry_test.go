package platform_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

type holdDelegationRetry struct {
	domain.Store
	released atomic.Bool
}
type delegationQueue struct{ domain.Reader }

func (s *holdDelegationRetry) View(ctx context.Context, fn func(domain.Reader) error) error {
	return s.Store.View(ctx, func(r domain.Reader) error {
		if s.released.Load() {
			return fn(r)
		}
		return fn(delegationQueue{r})
	})
}
func (r delegationQueue) WakeupQueue(n int, after domain.Wakeup, providers ...domain.WakeupProvider) ([]domain.Wakeup, error) {
	wakes, err := r.Reader.WakeupQueue(n, after, providers...)
	return slices.DeleteFunc(wakes, func(w domain.Wakeup) bool { return w.RetryOfTurnID != "" }), err
}

func TestSplitRetriesKeepDelegationBatch(t *testing.T) {
	for _, retryOwner := range []bool{true, false} {
		scenario := "delegate"
		if retryOwner {
			scenario = "owner"
		}
		t.Run(scenario, func(t *testing.T) {
			held := &holdDelegationRetry{}
			f := csvFixtureWithStore(t, "", 1, func(db domain.Store) domain.Store { held.Store = db; return held })
			admin := f.member(t, "管理员", domain.Permanent)
			owner := f.member(t, "开发", domain.Permanent)
			design := f.member(t, "策划", domain.Permanent)
			tester := f.member(t, "测试", domain.Permanent)
			if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{DefaultChatMemberID: &admin.ID}, csvKey("default")); err != nil {
				t.Fatal(err)
			}
			ready := collectBudgetRuns(f)
			run := f.p.run
			var refused atomic.Bool
			f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
				target := req.TaskArtifacts != nil && strings.HasPrefix(filepath.Base(req.TaskArtifacts.WriteDir), "owner-")
				if !retryOwner {
					target = req.SingleUse && strings.Contains(req.Prompt, `"question":"设计规则"`)
				}
				if target && refused.CompareAndSwap(false, true) {
					at := time.Now().UTC()
					return domain.ExecutionReceipt{State: domain.RunNotStarted, FinishedAt: &at, Provider: &domain.ProviderRunEvidence{Outcome: domain.ModelRateLimited}}, nil
				}
				return run(ctx, req, emit)
			}
			next := func(member domain.ID) rootBudgetRun {
				t.Helper()
				select {
				case x := <-ready:
					if x.id.MemberID != member {
						t.Fatalf("期望 %s，收到 %v", member, x.id)
					}
					return x
				case <-time.After(12 * time.Second):
					t.Fatalf("缺少 %s 的执行", member)
				}
				return rootBudgetRun{}
			}
			msg := f.message(t, domain.MessageInput{Content: "请开发网页游戏并测试"}, csvKey("request")).Message
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			chat := next(admin.ID)
			assign := func(title string, member domain.ID, depends ...domain.ID) domain.MessageResult {
				t.Helper()
				in := domain.ToolCreateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: title}, SourceMessageID: msg.ID, AssigneeMemberID: member, Title: title, DependsOn: depends}
				v, err := f.s.CallMemberTool(f.ctx, chat.id, domain.MemberCall{Name: domain.ToolCreateTask, Input: in, PayloadSHA256: csvKey(title).PayloadSHA256})
				if err != nil {
					t.Fatal(err)
				}
				return v.(domain.MessageResult)
			}
			task := assign("开发游戏并验收", owner.ID).Task
			a := assign("设计规则", design.ID).Delegation
			var dependencies []domain.ID
			if retryOwner {
				dependencies = []domain.ID{a.ID, domain.OwnerPrerequisite}
			}
			b := assign("验收规则", tester.ID, dependencies...).Delegation
			chat.finish <- "已分工"
			handback := func(x rootBudgetRun, id domain.ID, body string) {
				t.Helper()
				in := domain.ToolHandbackInput{ToolWrite: domain.ToolWrite{IdempotencyKey: body}, TaskID: task.ID, DelegationID: id, HandbackInput: domain.HandbackInput{ReadyForDependents: id == "", Report: body}}
				if _, err := f.s.CallMemberTool(f.ctx, x.id, domain.MemberCall{Name: domain.ToolHandbackWork, Input: in, PayloadSHA256: csvKey(body).PayloadSHA256}); err != nil {
					t.Fatal(err)
				}
				x.finish <- body
				waitFor(t, func() bool {
					done, err := f.s.AgentRun(f.ctx, x.id.TurnID)
					return err == nil && done.State == domain.RunSucceeded
				})
			}
			var firstOwner rootBudgetRun
			if retryOwner {
				handback(next(design.ID), a.ID, "策略交回")
			} else {
				firstOwner = next(owner.ID)
				firstOwner.finish <- "等待汇总"
				handback(next(tester.ID), b.ID, "规则可测")
			}
			page, err := f.s.Delegations(f.ctx, f.scope, task.ID, domain.PageQuery{})
			if err != nil || len(page.Items) != 2 || !refused.Load() {
				t.Fatalf("未进入预期重试状态 %+v %v", page, err)
			}
			jobs := map[domain.ID]domain.WorkDelegation{}
			for _, d := range page.Items {
				jobs[d.ID] = d
			}
			if retryOwner {
				if jobs[b.ID].State != domain.DelegationWaiting {
					t.Fatalf("负责人未开始时错误取消验收 %+v", jobs[b.ID])
				}
			} else {
				if jobs[a.ID].State != "queued" || jobs[a.ID].NeedsAttention {
					t.Fatalf("待重试分工误报失败 %+v", jobs[a.ID])
				}
				if err := held.Store.View(f.ctx, func(r domain.Reader) error {
					for _, prefix := range []string{domain.DelegationBatchIDPrefix, domain.DelegationInterimIDPrefix} {
						if _, err := r.Wakeup(domain.ID(prefix + string(firstOwner.id.TurnID))); !errors.Is(err, domain.NotFound) {
							t.Fatal("队友待重试时提前汇总")
						}
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			held.released.Store(true)
			if retryOwner {
				current := next(owner.ID)
				refreshed, err := f.s.Delegations(f.ctx, f.scope, task.ID, domain.PageQuery{})
				if err != nil || len(refreshed.Items) != 2 {
					t.Fatalf("重试重复分工 %+v %v", refreshed, err)
				}
				for _, d := range refreshed.Items {
					if d.AuthorTurnID != current.id.TurnID || d.AuthorAttemptID != current.id.AttemptID || d.DeliveryID != jobs[d.ID].DeliveryID {
						t.Fatalf("重试丢失原始投递或未绑定有效负责人 %+v", d)
					}
				}
				current.finish <- "准备集成"
				stage := next(owner.ID)
				if !strings.Contains(stage.request.Prompt, "策略交回") {
					t.Fatal("重试后没有收到先完成的结果")
				}
				handback(stage, "", "测试版本已就绪")
				handback(next(tester.ID), b.ID, "规则可测")
			} else {
				handback(next(design.ID), a.ID, "策略交回")
			}
			summary := next(owner.ID)
			if !strings.Contains(summary.request.Prompt, "规则可测") || !strings.Contains(summary.request.Prompt, "策略交回") || strings.Contains(summary.request.Prompt, "至少一项执行失败") {
				t.Fatal("重试后汇总丢失结果或误报失败")
			}
		})
	}
}
