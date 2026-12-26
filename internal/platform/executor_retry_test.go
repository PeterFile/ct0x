package platform_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func failedSwitch(t *testing.T, f *answerWorkspace, owner taskRun) domain.TaskDetails {
	t.Helper()
	f.complete(t, owner)
	var failed domain.TaskDetails
	waitFor(t, func() bool {
		var err error
		failed, err = f.s.Task(f.ctx, f.scope, f.task.ID)
		return err == nil && failed.ActiveAttemptID != owner.identity.AttemptID && failed.Status == domain.TaskFailed
	})
	return failed
}

func TestExecutorSwitchRetryAfterQuotaReset(t *testing.T) {
	reset := time.Now().UTC().Add(-time.Minute)
	f := switchFixture(t, true, domain.ExecutionReceipt{State: domain.RunNotStarted, WriteEvidence: domain.WriteInputNotSent, Provider: &domain.ProviderRunEvidence{Outcome: domain.ModelQuotaExhausted, ResetsAt: &reset}})
	first := f.next(t)
	if err := os.WriteFile(filepath.Join(first.request.CWD, "retained"), []byte("已核对日期"), 0600); err != nil {
		t.Fatal(err)
	}
	requestSwitch(t, f, first, domain.SwitchWait)
	failed := failedSwitch(t, f, first)
	if len(f.p.runs) != 2 || !failed.Startable {
		t.Fatalf("未启动结果应等待用户操作，调用数 %d，可重试 %v", len(f.p.runs), failed.Startable)
	}
	retry, err := f.s.StartAttempt(f.ctx, f.scope, f.task.ID, domain.AttemptInput{}, key("retry-quota"))
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
		return err == nil && (task.Status == domain.TaskFailed || len(f.running) > 0)
	})
	if len(f.running) == 0 {
		runs, err := f.s.AgentRuns(f.ctx, f.scope, f.owner.ID, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		t.Fatalf("额度已重置，手动重试仍未启动，状态 %s，原因 %s", runs.Items[0].State, runs.Items[0].Reason)
	}
	next := f.next(t)
	got, err := os.ReadFile(filepath.Join(next.request.CWD, "retained"))
	if err != nil || string(got) != "已核对日期" || next.identity.AttemptID != retry.ID || next.request.ProviderID != "other" || !strings.Contains(next.request.Prompt, "test passed") {
		t.Fatalf("手动重试未继承原工作树和工具结果 %v", err)
	}
	f.complete(t, next)
}

func TestExecutorSwitchRetryPendingWork(t *testing.T) {
	for _, mode := range []string{"input", "report"} {
		t.Run(mode, func(t *testing.T) {
			f := switchFixture(t, true)
			first := f.next(t)
			if err := os.WriteFile(filepath.Join(first.request.CWD, "retained"), []byte("核对日期"), 0600); err != nil {
				t.Fatal(err)
			}
			var peer taskRun
			var child domain.WorkDelegation
			if mode == "report" {
				var err error
				child, err = f.s.DelegateWork(f.ctx, f.scope, f.task.ID, domain.DelegationInput{DelegateMemberID: f.child.ID, Question: "补充日期信息"}, key("check"))
				if err != nil {
					t.Fatal(err)
				}
				peer = f.next(t)
			}
			requestSwitch(t, f, first, domain.SwitchWait)
			cfg := domain.BudgetConfig{Limits: []domain.BudgetLimit{{Scope: domain.TaskBudget, TargetID: f.task.ID, LimitUSD: 1}}, Rates: []domain.BudgetRate{}}
			if _, err := f.s.SaveBudgets(f.ctx, cfg, key("limit")); err != nil {
				t.Fatal(err)
			}
			if mode == "input" {
				failedSwitch(t, f, first)
			} else {
				f.complete(t, first)
				waitFor(t, func() bool {
					runs, err := f.s.AgentRuns(f.ctx, f.scope, f.owner.ID, domain.PageQuery{})
					return err == nil && len(runs.Items) == 2 && runs.Items[0].State == domain.RunNotStarted
				})
				args := fmt.Sprintf(`{"idempotency_key":"report","task_id":%q,"delegation_id":%q,"report":"日期已确认"}`, f.task.ID, child.ID)
				toolResponse[domain.WorkReport](t, f.tool(peer, domain.MemberMCPPath, "handback_work", args))
				f.complete(t, peer)
				current, err := f.s.Task(f.ctx, f.scope, f.task.ID)
				if err != nil || !current.Startable || current.Status != domain.TaskFailed || len(f.running) != 0 {
					t.Fatalf("延迟交回隐藏重试或自行启动，任务 %s，重试 %v，错误 %v", current.Status, current.Startable, err)
				}
			}
			cfg.Revision++
			cfg.Limits = []domain.BudgetLimit{}
			if _, err := f.s.SaveBudgets(f.ctx, cfg, key("restore")); err != nil {
				t.Fatal(err)
			}
			var input domain.TaskWorkInput
			var err error
			if mode == "input" {
				input, err = f.s.AddWorkInput(f.ctx, f.scope, f.task.ID, domain.WorkInput{Content: "保留新增金额列"}, key("add"))
			} else {
				_, err = f.s.StartAttempt(f.ctx, f.scope, f.task.ID, domain.AttemptInput{}, key("retry-report"))
			}
			if err != nil {
				t.Fatal(err)
			}
			next := f.next(t)
			got, err := os.ReadFile(filepath.Join(next.request.CWD, "retained"))
			if err != nil || string(got) != "核对日期" || next.request.ProviderID != "other" || !strings.Contains(next.request.Prompt, "test passed") {
				t.Fatalf("重试丢失了原进度 %v", err)
			}
			if mode == "input" {
				if !strings.Contains(next.request.Prompt, "保留新增金额列") {
					t.Error("新输入没有到达")
				}
				args := fmt.Sprintf(`{"idempotency_key":"confirm","work_input_id":%q}`, input.ID)
				toolResponse[domain.TaskWorkInput](t, f.tool(next, domain.MemberMCPPath, "confirm_work_input", args))
			} else if !strings.Contains(next.request.Prompt, "日期已确认") {
				t.Error("延迟交回没有到达")
			}
			f.complete(t, next)
			task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
			if err != nil || task.Status != domain.TaskCompleted || task.CompletedAttemptID != next.identity.AttemptID || len(f.running) != 0 {
				t.Fatalf("重试后不应再次唤醒，收到 %s %v", task.Status, err)
			}
		})
	}
}

func TestExecutorSwitchRetryGuardsAttemptAndKeepsUnacceptedInput(t *testing.T) {
	f := switchFixture(t, false)
	first := f.next(t)
	x := requestSwitch(t, f, first, domain.SwitchWait)
	cfg := domain.BudgetConfig{Limits: []domain.BudgetLimit{{Scope: domain.TaskBudget, TargetID: f.task.ID, LimitUSD: 1}}, Rates: []domain.BudgetRate{}}
	if _, err := f.s.SaveBudgets(f.ctx, cfg, key("limit")); err != nil {
		t.Fatal(err)
	}
	blocked := failedSwitch(t, f, first)
	retryPath := f.path() + "/attempts"
	body := func(id, attempt domain.ID) string {
		return fmt.Sprintf(`{"switch_id":%q,"active_attempt_id":%q}`, id, attempt)
	}
	initial := body(x.ID, blocked.ActiveAttemptID)
	response[any](t, f.request("POST", retryPath, body("stale", blocked.ActiveAttemptID), "wrong-switch", ""), 409)
	input, err := f.s.AddWorkInput(f.ctx, f.scope, f.task.ID, domain.WorkInput{Content: "保留第一条补充说明"}, key("still-blocked"))
	if err != nil {
		t.Fatal(err)
	}
	var latest domain.TaskDetails
	waitFor(t, func() bool {
		latest, err = f.s.Task(f.ctx, f.scope, f.task.ID)
		return err == nil && latest.ActiveAttemptID != blocked.ActiveAttemptID && latest.Status == domain.TaskFailed
	})
	loaded := response[domain.TaskDetails](t, f.request("GET", f.path(), "", "", ""), 200)
	if !loaded.Startable || loaded.RetryExecutorSwitch == nil || loaded.RetryExecutorSwitch.ID != x.ID || loaded.RetryExecutorSwitch.Status != domain.SwitchReady ||
		loaded.ActiveAttemptID != latest.ActiveAttemptID || len(f.running) != 0 {
		t.Fatal("未接收时丢失了重试授权或绕过预算")
	}
	response[any](t, f.request("POST", retryPath, initial, "stale-attempt", ""), 409)
	cfg.Revision++
	cfg.Limits = []domain.BudgetLimit{}
	if _, err = f.s.SaveBudgets(f.ctx, cfg, key("restore")); err != nil {
		t.Fatal(err)
	}
	current := body(x.ID, latest.ActiveAttemptID)
	accepted := response[domain.Attempt](t, f.request("POST", retryPath, current, "retry", ""), 201)
	duplicate := response[domain.Attempt](t, f.request("POST", retryPath, current, "retry", ""), 201)
	if duplicate.ID != accepted.ID {
		t.Fatal("重复提交创建了另一轮执行")
	}
	next := f.next(t)
	if next.identity.AttemptID != accepted.ID || !strings.Contains(next.request.Prompt, "保留第一条补充说明") || next.request.ProviderID != "other" {
		t.Fatal("多次预算拦截后丢失原输入或选择")
	}
	args := fmt.Sprintf(`{"idempotency_key":"confirm","work_input_id":%q}`, input.ID)
	toolResponse[domain.TaskWorkInput](t, f.tool(next, domain.MemberMCPPath, "confirm_work_input", args))
	f.complete(t, next)
	done, err := f.s.Task(f.ctx, f.scope, f.task.ID)
	if err != nil || done.Status != domain.TaskCompleted || done.RetryExecutorSwitch != nil || len(f.p.runs) != 2 {
		t.Fatalf("重试未按唯一接收回执完成 %s %v", done.Status, err)
	}
}

func TestExecutorSwitchRetryDeniesSideEffects(t *testing.T) {
	f := switchFixture(t, false, domain.ExecutionReceipt{State: domain.RunNotStarted, Usage: &domain.Usage{InputTokens: 1}})
	first := f.next(t)
	x := requestSwitch(t, f, first, domain.SwitchWait)
	blocked := failedSwitch(t, f, first)
	if blocked.Startable || blocked.RetryExecutorSwitch != nil {
		t.Fatal("可能已扣费的未启动回执不能重试")
	}
	_, err := f.s.StartAttempt(f.ctx, f.scope, f.task.ID, domain.AttemptInput{SwitchID: x.ID, ActiveAttemptID: blocked.ActiveAttemptID}, key("unsafe"))
	if !errors.Is(err, domain.Conflict) || len(f.p.runs) != 2 {
		t.Fatalf("有副作用时仍执行重试 %v", err)
	}
}

func TestExecutorSwitchForceWaitsForSteerReceipt(t *testing.T) {
	f := switchFixture(t, false)
	owner := f.next(t)
	x := requestSwitch(t, f, owner, domain.SwitchWait)
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		turn, err := tx.Turn(owner.identity.TurnID)
		if err != nil {
			return err
		}
		session, err := tx.Session(f.scope, turn.SessionID)
		if err != nil {
			return err
		}
		at := time.Now().UTC()
		m, err := tx.InsertMessage(domain.Message{ID: "pending-steer", Scope: f.scope, TaskID: f.task.ID, SubareaID: f.task.ID, SenderID: domain.LocalUser, SourceKind: domain.SourceUser, Content: "稍等，补充一列", CreatedAt: at})
		if err != nil {
			return err
		}
		entry := domain.SteerRecord{Scope: f.scope, MessageID: m.ID, TurnID: turn.ID, SessionID: turn.SessionID, MemberID: turn.MemberID, Generation: session.Generation, ClaimToken: turn.ClaimToken, State: domain.SteerStatePending, UpdatedAt: at}
		if err := tx.InsertMessageSteer(entry); err != nil {
			return err
		}
		return tx.UpdateMessageSteer(m.ID, domain.SteerStatePending, domain.SteerStateSending, at)
	}); err != nil {
		t.Fatal(err)
	}
	_, err := f.s.SwitchTaskExecutor(f.ctx, f.scope, f.task.ID, domain.ExecutorSwitchInput{TurnID: x.TurnID, Action: domain.SwitchForce, SwitchID: x.ID}, key("force"))
	if !errors.Is(err, domain.Conflict) {
		t.Fatalf("插话尚无回执时却中断了原执行 %v", err)
	}
	page, err := f.s.RunTargets(f.ctx, f.scope)
	if err != nil || len(page.Items) != 1 || page.Items[0].State != domain.RunRunning || page.Items[0].PendingSwitch == nil || page.Items[0].PendingSwitch.Status != domain.SwitchWaiting {
		t.Fatalf("原等待请求已丢失 %v", err)
	}
}

func TestExecutorSwitchRetryHonorsUnexpiredLimit(t *testing.T) {
	reset := time.Now().UTC().Add(time.Hour)
	f := switchFixture(t, false, domain.ExecutionReceipt{State: domain.RunNotStarted, WriteEvidence: domain.WriteInputNotSent, Provider: &domain.ProviderRunEvidence{Outcome: domain.ModelQuotaExhausted, ResetsAt: &reset}})
	owner := f.next(t)
	x := requestSwitch(t, f, owner, domain.SwitchWait)
	first := failedSwitch(t, f, owner)
	retry, err := f.s.StartAttempt(f.ctx, f.scope, f.task.ID, domain.AttemptInput{SwitchID: x.ID, ActiveAttemptID: first.ActiveAttemptID}, key("early"))
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		got, err := f.s.Task(f.ctx, f.scope, f.task.ID)
		return err == nil && got.ActiveAttemptID == retry.ID && got.Status == domain.TaskFailed && got.RetryExecutorSwitch != nil
	})
	if len(f.p.runs) != 2 {
		t.Fatal("额度未恢复，手动重试不应到达目标驱动")
	}
}

func TestExecutorSwitchBlockedInputsReachDependentTasks(t *testing.T) {
	f := switchFixture(t, false)
	first := f.next(t)
	second := createDependencyTask(t, f.fixture, "整理月报", f.child.ID, f.task.ID)
	third := createDependencyTask(t, f.fixture, "检查内容", f.owner.ID, second.ID)
	requestSwitch(t, f, first, domain.SwitchWait)
	for _, text := range []string{"增加金额列", "按日期排序"} {
		if _, err := f.s.AddWorkInput(f.ctx, f.scope, f.task.ID, domain.WorkInput{Content: text}, key(text)); err != nil {
			t.Fatal(err)
		}
	}
	cfg := domain.BudgetConfig{Limits: []domain.BudgetLimit{{Scope: domain.TaskBudget, TargetID: f.task.ID, LimitUSD: 1}}, Rates: []domain.BudgetRate{}}
	if _, err := f.s.SaveBudgets(f.ctx, cfg, key("deny")); err != nil {
		t.Fatal(err)
	}
	blocked := failedSwitch(t, f, first)
	if !blocked.Startable || blocked.RetryExecutorSwitch == nil {
		t.Fatal("切换失败没有保留恢复入口")
	}
	checkDependencyTask(t, f.fixture, second.ID, domain.TaskDependencyFailed, 0)
	checkDependencyTask(t, f.fixture, third.ID, domain.TaskDependencyFailed, 0)
	graph, err := f.s.TaskGraph(f.ctx, f.scope)
	if err != nil || len(graph.Nodes) != 3 {
		t.Fatalf("任务图读取失败 %v", err)
	}
	for _, node := range graph.Nodes {
		if node.ID != f.task.ID && node.Status != domain.TaskDependencyFailed {
			t.Fatalf("仍需人工恢复时下游显示为 %s", node.Status)
		}
	}
}

func TestExecutorSwitchRetryFromTaskGraph(t *testing.T) {
	f := switchFixture(t, true, domain.ExecutionReceipt{State: domain.RunNotStarted, WriteEvidence: domain.WriteInputNotSent})
	first := f.next(t)
	file := "notes"
	if err := os.WriteFile(filepath.Join(first.request.CWD, file), []byte("还要补上金额"), 0600); err != nil {
		t.Fatal(err)
	}
	requestSwitch(t, f, first, domain.SwitchWait)
	blocked := failedSwitch(t, f, first)
	retry := func(id domain.ID, name string) (domain.Task, error) {
		return f.s.RestoreTask(f.ctx, f.scope, f.task.ID, domain.RestoreTaskInput{ActiveAttemptID: id}, key(name))
	}
	if _, err := retry(first.identity.AttemptID, "stale-graph"); !errors.Is(err, domain.Conflict) {
		t.Fatalf("旧任务图可以重试新执行 %v", err)
	}
	restored, err := retry(blocked.ActiveAttemptID, "retry-graph")
	if err != nil {
		t.Fatal(err)
	}
	again, err := retry(blocked.ActiveAttemptID, "retry-graph")
	if err != nil || again.ActiveAttemptID != restored.ActiveAttemptID {
		t.Fatal("同一恢复请求启动了多次执行")
	}
	next := f.next(t)
	data, err := os.ReadFile(filepath.Join(next.request.CWD, file))
	if err != nil || string(data) != "还要补上金额" || next.request.CWD == first.request.CWD ||
		next.identity.AttemptID != restored.ActiveAttemptID || next.request.ProviderID != "other" ||
		next.request.Model != "pro" || !strings.Contains(next.request.Prompt, "test passed") {
		t.Fatalf("通过任务图重试时未保留切换目标或原进度 %v", err)
	}
	f.complete(t, next)
}

func TestExecutorSwitchLaterAnswerRetriesPendingDecisionOnce(t *testing.T) {
	f := switchFixture(t, true)
	owner := f.next(t)
	question1 := f.ask(t, owner, "需要日期列吗")
	question2 := f.ask(t, owner, "需要金额列吗")
	requestSwitch(t, f, owner, domain.SwitchWait)
	cfg := domain.BudgetConfig{Limits: []domain.BudgetLimit{{Scope: domain.TaskBudget, TargetID: f.task.ID, LimitUSD: 1}}, Rates: []domain.BudgetRate{}}
	if _, err := f.s.SaveBudgets(f.ctx, cfg, key("limit")); err != nil {
		t.Fatal(err)
	}
	f.complete(t, owner)
	if _, err := f.s.AnswerDecision(f.ctx, question1.ID, domain.AnswerInput{Version: question1.Version, Text: "保留日期"}, key("date")); err != nil {
		t.Fatal(err)
	}
	first := nextRun(t, f.p)
	if first.SessionID != owner.request.SessionID {
		t.Fatal("原执行不匹配")
	}
	waitBudgetStop(t, f.fixture, f.owner.ID, "模型单价")
	cfg.Revision++
	cfg.Limits = []domain.BudgetLimit{}
	if _, err := f.s.SaveBudgets(f.ctx, cfg, key("restore")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.AnswerDecision(f.ctx, question2.ID, domain.AnswerInput{Version: question2.Version, Text: "保留金额"}, key("amount")); err != nil {
		t.Fatal(err)
	}
	next := f.next(t)
	if next.request.ProviderID != "other" || !strings.Contains(next.request.Prompt, "保留日期") || !strings.Contains(next.request.Prompt, "保留金额") {
		t.Fatal("重试时没有收到两条已保存的答复")
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		wakes, err := r.TurnWakeups(next.identity.TurnID)
		if err != nil {
			return err
		}
		pending := map[domain.ID]bool{question1.SourceMessageID: true, question2.SourceMessageID: true}
		for _, w := range wakes {
			delivery, err := r.Delivery(f.scope, w.DeliveryID)
			if err != nil {
				return err
			}
			answer, err := r.Message(f.scope, delivery.MessageID)
			if err != nil {
				return err
			}
			if w.Reason != "decision_answer" || delivery.State != domain.DeliveryAccepted || delivery.RecipientMemberID != f.owner.ID || !pending[answer.ReplyToMessageID] {
				t.Errorf("额外的唤醒或答复投递错误 %s %s", w.Reason, delivery.State)
			}
			delete(pending, answer.ReplyToMessageID)
		}
		if len(pending) != 0 {
			t.Errorf("仍有 %d 条答复未接收", len(pending))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.complete(t, next)
	done, err := f.s.Task(f.ctx, f.scope, f.task.ID)
	if err != nil || done.Status != domain.TaskCompleted || done.CompletedAttemptID != next.identity.AttemptID || len(f.p.runs) != 1 {
		t.Fatalf("重复开轮或答复未接续 %s %v", done.Status, err)
	}
}
