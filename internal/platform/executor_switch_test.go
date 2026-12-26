package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/platform"
)

type switchProvider struct{ *testProvider }

func (p switchProvider) Probe(ctx context.Context) ([]domain.ProviderStatus, error) {
	statuses, err := p.testProvider.Probe(ctx)
	statuses[0].Models = []domain.ProviderModel{{ID: "base", ThinkingLevels: []string{"low", "high"}}}
	target := statuses[0]
	target.ID = "other"
	target.Models = []domain.ProviderModel{{ID: "pro", ThinkingLevels: []string{"low", "high"}}, {ID: "hidden", IsHidden: true}}
	weaker := target
	weaker.ID, weaker.MCPToolRoute = "no-tools", false
	return append(statuses, target, weaker), err
}

func switchFixture(t *testing.T, git bool, refuse ...domain.ExecutionReceipt) *answerWorkspace {
	t.Helper()
	var f answerWorkspace
	if git {
		f.root = t.TempDir()
		f.git(t, "init", "-q")
		f.git(t, "commit", "--allow-empty", "-qm", "base")
	}
	f.fixture = newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), f.root)
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	f.executor = switchProvider{f.p}
	var err error
	f.s, err = platform.New(f.serviceConfig, f.db, f.executor)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.s.Close() })
	f.server, err = httpapi.NewServerWithConfig(httpapi.Config{Address: httpapi.DefaultAddress, UserVersion: 100}, f.s, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.owner = f.member(t, "负责人", domain.Permanent)
	f.child = f.member(t, "协作成员", domain.Permanent)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Enabled: true, AllowPreparation: true, CoordinatorMemberID: f.owner.ID, DiscussionBudget: 4}, key("team")); err != nil {
		t.Fatal(err)
	}
	f.task, _ = f.startCodingTask(t, f.owner)
	f.running = make(chan taskRun, 8)
	f.wait = 15 * time.Second
	var refused atomic.Bool
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if req.ProviderID == "other" && len(refuse) != 0 && refused.CompareAndSwap(false, true) {
			return refuse[0], nil
		}
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "stub-session"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		identity, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return domain.ExecutionReceipt{}, err
		}
		run := taskRun{request: req, identity: identity, release: make(chan struct{}), outcome: make(chan domain.RunState, 1)}
		for _, tool := range []domain.ProviderToolActivity{
			{Key: "one", Kind: domain.LiveCommand, State: domain.LiveToolSucceeded, LiveToolDetails: domain.LiveToolDetails{Summary: "已验证导出", Detail: "test passed"}},
			{Key: "unsafe", Kind: domain.LiveCommand, State: domain.LiveToolFailed, LiveToolDetails: domain.LiveToolDetails{Detail: "https://example.invalid/?token=fixture-private", Error: "authorization=fixture-passphrase"}},
			{Key: "two", Kind: domain.LiveEdit, State: domain.LiveToolRunning, LiveToolDetails: domain.LiveToolDetails{Summary: "待补字段", Detail: "finish extra fields"}},
		} {
			if err := emit(domain.ProviderEvent{Activity: &domain.ProviderActivity{Tool: &tool}}); err != nil {
				return domain.ExecutionReceipt{}, err
			}
		}
		f.running <- run
		receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, NativeSessionID: "stub-session"}
		select {
		case receipt.State = <-run.outcome:
			receipt.Text = "不应发出的旧回复"
		case <-run.release:
		case <-ctx.Done():
			return receipt, ctx.Err()
		}
		end := time.Now().UTC()
		receipt.FinishedAt = &end
		return receipt, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	return &f
}

func TestExecutorSwitchWaitCancel(t *testing.T) {
	f := switchFixture(t, false)
	owner := f.next(t)
	path := f.path() + "/executor-switch"
	in := fmt.Sprintf(`{"turn_id":%q,"action":"wait","target":{"provider_id":"other","model":"pro","thinking_level":"high"}}`, owner.identity.TurnID)
	var waiting struct {
		ID     domain.ID       `json:"id"`
		Status string          `json:"status"`
		Target domain.BotModel `json:"target"`
	}
	for range 2 {
		rec := f.request("POST", path, in, "wait", "")
		last := waiting.ID
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &waiting) != nil || waiting.Status != "waiting" || waiting.Target.ThinkingLevel != "high" || waiting.ID == "" || last != "" && last != waiting.ID {
			t.Fatalf("等待切换失败 %d %s", rec.Code, rec.Body.String())
		}
	}
	cancel := func(id domain.ID, key string) int {
		body := fmt.Sprintf(`{"turn_id":%q,"action":"cancel","switch_id":%q}`, owner.identity.TurnID, id)
		return f.request("POST", path, body, key, "").Code
	}
	if code := cancel("stale", "wrong"); code != 409 {
		t.Fatalf("过时请求不应覆盖当前切换，收到 %d", code)
	}
	if code := cancel(waiting.ID, "cancel"); code != 200 {
		t.Fatalf("撤销失败 %d", code)
	}
	f.complete(t, owner)
	got, err := f.s.Task(f.ctx, f.scope, f.task.ID)
	if err != nil || got.Status != domain.TaskCompleted || got.CompletedAttemptID != owner.identity.AttemptID {
		t.Fatalf("撤销后应仍由原负责人完成任务，收到 %s %v", got.Status, err)
	}
}

func requestSwitch(t *testing.T, f *answerWorkspace, run taskRun, action domain.ExecutorSwitchAction) domain.ExecutorSwitch {
	t.Helper()
	target := domain.BotModel{ProviderID: "other", Model: "pro", ThinkingLevel: "high"}
	in := domain.ExecutorSwitchInput{TurnID: run.identity.TurnID, Action: action, Target: &target}
	out, err := f.s.SwitchTaskExecutor(f.ctx, f.scope, f.task.ID, in, key("switch-"+string(run.identity.TurnID)))
	if err != nil || out.Target != target || out.TurnID != in.TurnID || out.ID == "" {
		t.Fatalf("切换请求 %s %+v %v", action, out, err)
	}
	return out
}

func TestExecutorSwitchContinuesSealedWork(t *testing.T) {
	for _, mode := range []string{"wait", "force", "late_success"} {
		t.Run(mode, func(t *testing.T) {
			f := switchFixture(t, true)
			owner := f.next(t)
			name := filepath.Join(owner.request.CWD, "draft")
			if err := os.WriteFile(name, []byte("未提交的日期列"), 0600); err != nil {
				t.Fatal(err)
			}
			cancels := make(chan string, 2)
			f.p.cancelRun = func(provider string, p domain.ProcessIdentity, claim string) error {
				if provider != "test" || p != process {
					t.Error("中断了错误的驱动或进程")
				}
				cancels <- claim
				return nil
			}
			x := requestSwitch(t, f, owner, domain.SwitchWait)
			if mode != "wait" {
				for range 2 {
					forced, err := f.s.SwitchTaskExecutor(f.ctx, f.scope, f.task.ID, domain.ExecutorSwitchInput{Action: domain.SwitchForce, TurnID: x.TurnID, SwitchID: x.ID}, key("force"))
					if err != nil || forced.Status != domain.SwitchStopping {
						t.Fatalf("立即切换失败 %v", err)
					}
				}
				if len(cancels) != 1 || <-cancels != owner.request.ClaimToken {
					t.Fatal("原执行未收到唯一的定向取消信号")
				}
				x.Status = domain.SwitchStopping
			}
			targets, err := f.s.RunTargets(f.ctx, f.scope)
			if err != nil || len(targets.Items) != 1 || targets.Items[0].CurrentModel == nil || targets.Items[0].CurrentModel.ProviderID != "test" ||
				targets.Items[0].PendingSwitch == nil || *targets.Items[0].PendingSwitch != x || len(f.running) != 0 || len(cancels) != 0 {
				t.Fatalf("原执行仍在继续，状态错误 %+v %v", targets, err)
			}
			switch mode {
			case "wait":
				close(owner.release)
			case "force":
				owner.outcome <- domain.RunAborted
			case "late_success":
				owner.outcome <- domain.RunSucceeded
			}
			next := f.next(t)
			if next.request.ProviderID != "other" || next.request.Model != "pro" || next.request.ThinkingLevel != "high" ||
				next.request.NativeSessionID != "" || next.request.SessionID == owner.request.SessionID || next.request.CWD == owner.request.CWD || next.request.CWD == f.root {
				t.Fatal("切换后未使用选定的执行方式、新会话和独立工作树")
			}
			var packet struct {
				Handoff struct {
					Tools []domain.LiveToolActivity `json:"tools"`
				} `json:"executor_handoff"`
			}
			if err := json.Unmarshal([]byte(next.request.Prompt), &packet); err != nil || len(packet.Handoff.Tools) != 3 || packet.Handoff.Tools[0].Detail != "test passed" ||
				strings.Contains(next.request.Prompt, "fixture-passphrase") || strings.Contains(next.request.Prompt, "example.invalid") ||
				strings.Contains(next.request.Prompt, "不应发出的旧回复") ||
				!packet.Handoff.Tools[2].Uncertain || !strings.Contains(next.request.Prompt, "请修改文件并发布结果") || strings.Contains(next.request.SystemPrompt, "test passed") {
				t.Fatalf("工具结果、未完成步骤或原目标缺失 %+v %v", packet.Handoff, err)
			}
			for _, dir := range []string{owner.request.CWD, next.request.CWD} {
				data, err := os.ReadFile(filepath.Join(dir, "draft"))
				if err != nil || string(data) != "未提交的日期列" {
					t.Fatalf("切换丢失了未提交的文件 %s %v", data, err)
				}
			}
			if f.git(t, "status", "--porcelain") != "" {
				t.Fatal("切换修改了项目原目录")
			}
			if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
				source, err := tx.Turn(x.TurnID)
				if err != nil {
					return err
				}
				if mode != "wait" && (source.CancelRequestedAt == nil || source.ReplyMessageID != "") {
					t.Error("被中断的执行发布了迟到的回复")
				}
				before, err := tx.RootBudgetActivity(f.scope, source.DeliveryID)
				if err != nil {
					return err
				}
				turn, err := tx.Turn(next.identity.TurnID)
				if err != nil {
					return err
				}
				after, err := tx.RootBudgetActivity(f.scope, turn.DeliveryID)
				if err != nil {
					return err
				}
				if before.RootMessageID == "" || after.RootMessageID != before.RootMessageID {
					t.Error("切换重置了本次请求预算")
				}
				source.State = domain.RunRunning
				if err := tx.UpdateTurn(source, source.ClaimToken); !errors.Is(err, domain.PreconditionFailed) {
					t.Errorf("已结算的执行接受了迟到回执 %v", err)
				}
				member, err := tx.Member(f.scope, f.owner.ID)
				if err == nil && (member.ProviderID != "test" || member.Model != "" || member.ThinkingLevel != "") {
					t.Error("修改了成员默认模型")
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
			f.complete(t, next)
			task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
			if err != nil || task.Status != domain.TaskCompleted || task.CompletedAttemptID != next.identity.AttemptID || len(f.running) != 0 {
				t.Fatalf("续做未完成或重复启动 %s %v", task.Status, err)
			}
		})
	}
}

func TestExecutorSwitchRespectsPendingInputAndDecisions(t *testing.T) {
	for _, mode := range []string{"queue", "answer"} {
		t.Run(mode, func(t *testing.T) {
			f := switchFixture(t, true)
			owner := f.next(t)
			if err := os.WriteFile(filepath.Join(owner.request.CWD, "draft"), []byte("已有草稿"), 0600); err != nil {
				t.Fatal(err)
			}
			var q domain.Decision
			var in domain.TaskWorkInput
			if mode == "answer" {
				q = f.ask(t, owner, "需要金额列吗")
			} else {
				f.message(t, domain.MessageInput{QueueTurnID: owner.identity.TurnID, Content: "保留日期字段"}, key("queued"))
				waitFor(t, func() bool {
					got, err := f.s.WorkInputs(f.ctx, f.scope, f.task.ID, domain.PageQuery{})
					if err == nil && len(got.Items) == 1 {
						in = got.Items[0]
						return true
					}
					return false
				})
			}
			requestSwitch(t, f, owner, domain.SwitchForce)
			owner.outcome <- domain.RunAborted
			if mode == "answer" {
				waitFor(t, func() bool {
					run, err := f.s.AgentRun(f.ctx, owner.identity.TurnID)
					return err == nil && run.State == domain.RunAborted
				})
				task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
				if err != nil || task.Status != "waiting_answer" || len(f.running) != 0 {
					t.Fatalf("存在待答问题时提前续做 %s %v", task.Status, err)
				}
				reopenFixture(t, &f.fixture)
				if err := f.s.Start(f.ctx); err != nil {
					t.Fatal(err)
				}
				f.answer(t, q)
			}
			next := f.next(t)
			if next.request.ProviderID != "other" || next.request.Model != "pro" || !strings.Contains(next.request.Prompt, "executor_handoff") {
				t.Fatal("未把原执行的进度和目标模型交给已有输入")
			}
			data, err := os.ReadFile(filepath.Join(next.request.CWD, "draft"))
			if err != nil || string(data) != "已有草稿" {
				t.Fatalf("未转交原工作树 %v", err)
			}
			if mode == "queue" {
				if !strings.Contains(next.request.Prompt, "保留日期字段") {
					t.Error("队列内容丢失")
				}
				args := fmt.Sprintf(`{"idempotency_key":"confirm","work_input_id":%q}`, in.ID)
				toolResponse[domain.TaskWorkInput](t, f.tool(next, domain.MemberMCPPath, "confirm_work_input", args))
			}
			f.complete(t, next)
			task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
			if err != nil || task.Status != domain.TaskCompleted || len(f.running) != 0 {
				t.Fatalf("已有输入外又生成了一轮 %s %v", task.Status, err)
			}
		})
	}
}

func TestExecutorSwitchDoesNotInterruptDelegation(t *testing.T) {
	f := switchFixture(t, false)
	owner := f.next(t)
	child, err := f.s.DelegateWork(f.ctx, f.scope, f.task.ID, domain.DelegationInput{DelegateMemberID: f.child.ID, Question: "核对导出列"}, key("delegate"))
	if err != nil {
		t.Fatal(err)
	}
	peer := f.next(t)
	target := domain.BotModel{ProviderID: "other", Model: "pro"}
	if _, err := f.s.SwitchTaskExecutor(f.ctx, f.scope, f.task.ID, domain.ExecutorSwitchInput{Action: domain.SwitchForce, TurnID: peer.identity.TurnID, Target: &target}, key("wrong-owner")); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("允许切换委派成员 %v", err)
	}
	requestSwitch(t, f, owner, domain.SwitchForce)
	got, err := f.s.AgentRun(f.ctx, peer.identity.TurnID)
	if err != nil || got.State != domain.RunRunning {
		t.Fatalf("误中断委派 %v", err)
	}
	owner.outcome <- domain.RunAborted
	next := f.next(t)
	args := fmt.Sprintf(`{"idempotency_key":"report","task_id":%q,"delegation_id":%q,"report":"日期已核实"}`, f.task.ID, child.ID)
	report := toolResponse[domain.WorkReport](t, f.tool(peer, domain.MemberMCPPath, "handback_work", args))
	if report.DelegationID != child.ID || report.MemberID != f.child.ID {
		t.Fatal("委派成员失去交回权限")
	}
	f.complete(t, peer)
	f.complete(t, next)
	summary := f.next(t)
	if summary.request.ProviderID != "other" || !strings.Contains(summary.request.Prompt, "日期已核实") {
		t.Fatal("汇总没有保留选择的模型和同伴结果")
	}
	f.complete(t, summary)
}

func TestExecutorSwitchRejectsInvalidAndUnavailableTargets(t *testing.T) {
	f := switchFixture(t, false)
	owner := f.next(t)
	for i, target := range []domain.BotModel{
		{ProviderID: "test"}, {ProviderID: "missing"}, {ProviderID: "other", Model: "hidden"},
		{ProviderID: "other", Model: "unknown"}, {ProviderID: "other", Model: "pro", ThinkingLevel: "unsupported"},
		{ProviderID: "other", ThinkingLevel: "high"},
	} {
		if _, err := f.s.SwitchTaskExecutor(f.ctx, f.scope, f.task.ID, domain.ExecutorSwitchInput{Action: domain.SwitchForce, TurnID: owner.identity.TurnID, Target: &target}, key(fmt.Sprintf("invalid-%d", i))); !errors.Is(err, domain.Invalid) {
			t.Fatalf("未拒绝无效目标 %+v %v", target, err)
		}
	}
	weaker := domain.BotModel{ProviderID: "no-tools", Model: "pro"}
	if _, err := f.s.SwitchTaskExecutor(f.ctx, f.scope, f.task.ID, domain.ExecutorSwitchInput{Action: domain.SwitchForce, TurnID: owner.identity.TurnID, Target: &weaker}, key("weaker")); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("目标缺少工具权限却仍然切换 %v", err)
	}
	cfg := domain.BudgetConfig{Limits: []domain.BudgetLimit{{Scope: domain.TaskBudget, TargetID: f.task.ID, LimitUSD: 1}}, Rates: []domain.BudgetRate{}}
	if _, err := f.s.SaveBudgets(f.ctx, cfg, key("limit")); err != nil {
		t.Fatal(err)
	}
	target := domain.BotModel{ProviderID: "other", Model: "pro"}
	if _, err := f.s.SwitchTaskExecutor(f.ctx, f.scope, f.task.ID, domain.ExecutorSwitchInput{Action: domain.SwitchForce, TurnID: owner.identity.TurnID, Target: &target}, key("budget")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("绕过了目标模型预算 %v", err)
	}
	run, err := f.s.AgentRun(f.ctx, owner.identity.TurnID)
	if err != nil || run.State != domain.RunRunning {
		t.Fatalf("切换预检失败却打断原执行 %v", err)
	}
	f.complete(t, owner)
}

func TestExecutorSwitchUnknownExitStaysBlocked(t *testing.T) {
	f := switchFixture(t, false)
	owner := f.next(t)
	requestSwitch(t, f, owner, domain.SwitchForce)
	owner.outcome <- domain.RunUnknown
	waitFor(t, func() bool {
		got, err := f.s.AgentRun(f.ctx, owner.identity.TurnID)
		return err == nil && got.State == domain.RunUnknown
	})
	got, err := f.s.Task(f.ctx, f.scope, f.task.ID)
	if err != nil || got.Status != domain.TaskBlocked || len(f.running) != 0 {
		t.Fatalf("退出未核实仍然续做，任务 %s %v", got.Status, err)
	}
}

func TestExecutorSwitchDoesNotRepeatConfirmedDelivery(t *testing.T) {
	f := switchFixture(t, false)
	owner := f.next(t)
	requestSwitch(t, f, owner, domain.SwitchWait)
	args := fmt.Sprintf(`{"idempotency_key":"completed","task_id":%q,"report":"已交付完整结果","outcome":"completed"}`, f.task.ID)
	toolResponse[domain.WorkReport](t, f.tool(owner, domain.MemberMCPPath, "handback_work", args))
	f.complete(t, owner)
	task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
	if err != nil || task.Status != domain.TaskCompleted || task.CompletedAttemptID != owner.identity.AttemptID || len(f.running) != 0 {
		t.Fatalf("已明确完成的交付不应重复启动 %s %v", task.Status, err)
	}
}

func TestExecutorSwitchRechecksBudgetBeforeLaunch(t *testing.T) {
	f := switchFixture(t, true)
	owner := f.next(t)
	if err := os.WriteFile(filepath.Join(owner.request.CWD, "before-budget"), []byte("已提交给执行器的草稿"), 0600); err != nil {
		t.Fatal(err)
	}
	requestSwitch(t, f, owner, domain.SwitchWait)
	cfg := domain.BudgetConfig{Limits: []domain.BudgetLimit{{Scope: domain.TaskBudget, TargetID: f.task.ID, LimitUSD: 1}}, Rates: []domain.BudgetRate{}}
	if _, err := f.s.SaveBudgets(f.ctx, cfg, key("limit")); err != nil {
		t.Fatal(err)
	}
	f.complete(t, owner)
	first := nextRun(t, f.p)
	if first.SessionID != owner.request.SessionID {
		t.Fatal("原执行记录丢失")
	}
	waitBudgetStop(t, f.fixture, f.owner.ID, "模型单价")
	task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
	if err != nil || task.Status != domain.TaskFailed || !task.Startable {
		t.Fatalf("准入失败必须保留任务和重试入口，收到 %s %v", task.Status, err)
	}
	cfg.Revision++
	cfg.Limits = []domain.BudgetLimit{}
	if _, err = f.s.SaveBudgets(f.ctx, cfg, key("restore")); err != nil {
		t.Fatal(err)
	}
	retry, err := f.s.StartAttempt(f.ctx, f.scope, f.task.ID, domain.AttemptInput{}, key("retry"))
	if err != nil {
		t.Fatal(err)
	}
	next := f.next(t)
	got, err := os.ReadFile(filepath.Join(next.request.CWD, "before-budget"))
	if err != nil || string(got) != "已提交给执行器的草稿" || next.identity.AttemptID != retry.ID ||
		next.request.ProviderID != "other" || !strings.Contains(next.request.Prompt, "test passed") {
		t.Fatalf("恢复预算后未能从原进度重试 %v", err)
	}
	f.complete(t, next)
	finished, err := f.s.Task(f.ctx, f.scope, f.task.ID)
	if err != nil || finished.Status != domain.TaskCompleted || finished.CompletedAttemptID != retry.ID {
		t.Fatalf("重试未完成任务 %s %v", finished.Status, err)
	}
}

func TestExecutorSwitchTargetQuotaAndPinnedAccount(t *testing.T) {
	t.Run("quota", func(t *testing.T) {
		f := switchFixture(t, false)
		owner := f.next(t)
		err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
			source, err := tx.Turn(owner.identity.TurnID)
			if err != nil {
				return err
			}
			return tx.RecordRouteLimit(domain.ExecutionRoute{ProviderID: "other"}, source.WakeupID, domain.RouteLimit{Outcome: domain.ModelQuotaExhausted, ObservedAt: time.Now().UTC()})
		})
		if err != nil {
			t.Fatal(err)
		}
		target := domain.BotModel{ProviderID: "other", Model: "pro"}
		if _, err := f.s.SwitchTaskExecutor(f.ctx, f.scope, f.task.ID, domain.ExecutorSwitchInput{Action: domain.SwitchForce, TurnID: owner.identity.TurnID, Target: &target}, key("quota")); !errors.Is(err, domain.Conflict) {
			t.Fatalf("额度耗尽后仍然发起切换 %v", err)
		}
		f.complete(t, owner)
	})
	t.Run("pinned", func(t *testing.T) {
		f, member, policy, _ := routingFixture(t)
		member.AccountPolicy = &domain.AccountPolicy{AccountID: policy.Accounts[0]}
		if _, err := f.s.SaveMember(f.ctx, f.scope, member.ID, member.MemberInput, key("pin")); err != nil {
			t.Fatal(err)
		}
		running := make(chan domain.ID, 1)
		release := make(chan struct{})
		f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
			at := time.Now().UTC()
			if err := emit(domain.ProviderEvent{AcceptedAt: &at, Process: &process}); err != nil {
				return domain.ExecutionReceipt{}, err
			}
			who, err := f.s.AuthenticateMember(ctx, req.MCPToken)
			if err != nil {
				return domain.ExecutionReceipt{}, err
			}
			running <- who.TurnID
			select {
			case <-release:
			case <-ctx.Done():
			}
			end := time.Now().UTC()
			return domain.ExecutionReceipt{State: domain.RunSucceeded, AcceptedAt: &at, Process: process, FinishedAt: &end}, nil
		}
		task, _ := f.startCodingTask(t, member)
		select {
		case id := <-running:
			target := domain.BotModel{ProviderID: "claude", Model: "economy", ThinkingLevel: "low"}
			if _, err := f.s.SwitchTaskExecutor(f.ctx, f.scope, task.ID, domain.ExecutorSwitchInput{Action: domain.SwitchForce, TurnID: id, Target: &target}, key("pinned")); !errors.Is(err, domain.Forbidden) {
				t.Fatalf("跨服务商绕过了成员固定账号 %v", err)
			}
			close(release)
		case <-time.After(5 * time.Second):
			t.Fatal("固定账号没有运行")
		}
	})
}

func TestExecutorSwitchPreservesOldWorktreeOnSealMismatch(t *testing.T) {
	f := switchFixture(t, true)
	first := f.next(t)
	path := filepath.Join(first.request.CWD, "changes")
	if err := os.WriteFile(path, []byte("initial"), 0600); err != nil {
		t.Fatal(err)
	}
	q := f.ask(t, first, "需要附加列吗")
	requestSwitch(t, f, first, domain.SwitchWait)
	f.complete(t, first)
	if err := os.WriteFile(path, []byte("edited"), 0600); err != nil {
		t.Fatal(err)
	}
	f.answer(t, q)
	waitFor(t, func() bool {
		page, err := f.s.AgentRuns(f.ctx, f.scope, f.owner.ID, domain.PageQuery{})
		if err != nil {
			return false
		}
		for _, run := range page.Items {
			if run.State == domain.RunNotStarted && strings.Contains(run.Reason, "工作树") {
				return true
			}
		}
		return false
	})
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "edited" || len(f.running) != 0 {
		t.Fatalf("工作树封存变化后仍然续做或覆盖文件 %v", err)
	}
}
