package platform_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

type reservedBudgetUsage struct {
	root                 domain.ID
	pairLimit, turnLimit bool
}

type reservedBudgetStore struct {
	domain.Store
	usage atomic.Pointer[reservedBudgetUsage]
}

type reservedBudgetReader struct {
	domain.Reader
	usage *reservedBudgetUsage
}

func (r reservedBudgetReader) RootBudgetUsage(scope domain.Scope, root, actor, recipient domain.ID, at time.Time) (domain.RootBudgetUsage, error) {
	usage, err := r.Reader.RootBudgetUsage(scope, root, actor, recipient, at)
	if r.usage != nil && r.usage.root == root {
		if r.usage.pairLimit {
			usage.PairWakeups = 2
		} else {
			usage.RunTime += 31 * time.Minute
		}
		if r.usage.turnLimit {
			usage.Turns = 8
		}
	}
	return usage, err
}

type reservedBudgetTx struct {
	domain.Transaction
	usage *reservedBudgetUsage
}

func (tx reservedBudgetTx) RootBudgetUsage(scope domain.Scope, root, actor, recipient domain.ID, at time.Time) (domain.RootBudgetUsage, error) {
	return reservedBudgetReader{tx.Transaction, tx.usage}.RootBudgetUsage(scope, root, actor, recipient, at)
}

func (s *reservedBudgetStore) View(ctx context.Context, fn func(domain.Reader) error) error {
	return s.Store.View(ctx, func(r domain.Reader) error {
		return fn(reservedBudgetReader{r, s.usage.Load()})
	})
}

func (s *reservedBudgetStore) Update(ctx context.Context, fn func(domain.Transaction) error) error {
	return s.Store.Update(ctx, func(tx domain.Transaction) error {
		return fn(reservedBudgetTx{tx, s.usage.Load()})
	})
}

func TestReservedOwnerDependentSplitSurvivesElapsedBudget(t *testing.T) {
	for _, scenario := range []string{"partial", "completed", "missing_report", "failed_after_report", "turn_limit", "circuit_open"} {
		t.Run(scenario, func(t *testing.T) { testReservedOwnerSplit(t, scenario) })
	}
}

func TestReservedOwnerSplitHandoffs(t *testing.T) {
	for _, scenario := range []string{"final_report", "interim_missing_report"} {
		t.Run(scenario, func(t *testing.T) { testReservedOwnerSplit(t, scenario) })
	}
}

func testReservedOwnerSplit(t *testing.T, scenario string) {
	interim := scenario == "interim_missing_report"
	completed := scenario == "completed" || scenario == "missing_report" || scenario == "failed_after_report" || interim
	clock := &reservedBudgetStore{}
	f := csvFixtureWithStore(t, "", 1, func(db domain.Store) domain.Store { clock.Store = db; return clock })
	admin := f.member(t, "管理员", domain.Permanent)
	owner := f.member(t, "开发负责人", domain.Permanent)
	qa := f.member(t, "验收成员", domain.Permanent)
	extra := f.member(t, "追加成员", domain.Permanent)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Enabled: true, AllowPreparation: true,
		CoordinatorMemberID: admin.ID, MaxInviteHops: 2, DiscussionBudget: 4}, csvKey("policy")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{DefaultChatMemberID: &admin.ID}, csvKey("default")); err != nil {
		t.Fatal(err)
	}
	ready := collectBudgetRuns(f)
	if scenario == "failed_after_report" {
		run := f.p.run
		f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
			receipt, err := run(ctx, req, emit)
			if receipt.Text == "验收报告已写入但本轮失败" {
				receipt.State = domain.RunFailed
			}
			return receipt, err
		}
	}
	source := f.message(t, domain.MessageInput{Content: "请开发网页游戏并测试"}, csvKey("request")).Message
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	var notices int
	acknowledge := func(run rootBudgetRun) {
		t.Helper()
		notices++
		if !completed || notices > 1 || run.id.MemberID != admin.ID || run.id.TaskID != "" {
			t.Fatalf("额外的模型运行 %s %s", run.id.MemberID, run.id.TaskID)
		}
		run.finish <- "收到负责人交回"
	}
	next := func(member, task domain.ID) rootBudgetRun {
		t.Helper()
		deadline := time.After(12 * time.Second)
		for {
			select {
			case run := <-ready:
				if run.id.MemberID == admin.ID && member != admin.ID {
					acknowledge(run)
					continue
				}
				if run.id.MemberID != member || run.id.TaskID != task {
					t.Fatalf("期望 %s 执行 %s，实际 %s 执行 %s", member, task, run.id.MemberID, run.id.TaskID)
				}
				return run
			case <-deadline:
				t.Fatalf("缺少 %s 对 %s 的执行", member, task)
				return rootBudgetRun{}
			}
		}
	}
	call := func(run rootBudgetRun, name domain.ToolName, key string, input any) any {
		t.Helper()
		out, err := f.s.CallMemberTool(f.ctx, run.id, domain.MemberCall{Name: name, Input: input, PayloadSHA256: csvKey(key).PayloadSHA256})
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		return out
	}
	chat := next(admin.ID, "")
	assign := func(title string, member domain.ID, depends ...domain.ID) domain.MessageResult {
		t.Helper()
		in := domain.ToolCreateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: title}, SourceMessageID: source.ID,
			AssigneeMemberID: member, Title: title, DependsOn: depends}
		return call(chat, domain.ToolCreateTask, title, in).(domain.MessageResult)
	}
	task := assign("开发游戏并验收", owner.ID).Task
	dependencies := []domain.ID{domain.OwnerPrerequisite}
	var design *domain.WorkDelegation
	if interim {
		design = assign("设计规则", extra.ID).Delegation
		if design == nil || design.Status != "queued" || design.ID == "" {
			t.Fatal("缺少预排设计")
		}
		dependencies = []domain.ID{design.ID, domain.OwnerPrerequisite}
	}
	queued := assign("验收游戏", qa.ID, dependencies...).Delegation
	if task == nil || queued == nil || queued.ID == "" || queued.Status != "queued" {
		t.Fatalf("缺少预排分工 %+v %+v", task, queued)
	}
	chat.finish <- "已分工"
	build := next(owner.ID, task.ID)
	current := func() domain.WorkDelegation {
		t.Helper()
		ds, err := f.s.Delegations(f.ctx, f.scope, task.ID, domain.PageQuery{})
		if interim && err == nil && len(ds.Items) == 2 {
			for _, d := range ds.Items {
				if d.ID == queued.ID {
					return d
				}
			}
		}
		if err != nil || len(ds.Items) != 1 || ds.Items[0].ID != queued.ID {
			t.Fatalf("预排验收被替换或重复分派 %+v %v", ds, err)
		}
		return ds.Items[0]
	}
	reserved := current()
	if reserved.Status != domain.DelegationWaiting || reserved.WakeupState != domain.WakeupPending || reserved.TurnID != "" {
		t.Fatalf("验收未等待负责人交回 %+v", reserved)
	}
	if err := clock.View(f.ctx, func(r domain.Reader) error {
		a, err := r.RootBudgetActivity(f.scope, reserved.DeliveryID)
		if err != nil || a.RootMessageID != source.ID || a.ActorID != admin.ID || a.RecipientID != qa.ID || a.Directed {
			t.Fatalf("验收尚未登记为本次请求的初始分工 %+v %v", a, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	handback := func(run rootBudgetRun, delegation domain.ID, text string) domain.WorkReport {
		t.Helper()
		in := domain.ToolHandbackInput{ToolWrite: domain.ToolWrite{IdempotencyKey: text}, TaskID: task.ID,
			DelegationID: delegation, HandbackInput: domain.HandbackInput{Report: text, ReadyForDependents: delegation == ""}}
		if completed && delegation == "" {
			in.Outcome = domain.TaskCompleted
		}
		report := call(run, domain.ToolHandbackWork, text, in).(domain.WorkReport)
		run.finish <- text
		return report
	}
	if interim {
		build.finish <- "等待设计"
		handback(next(extra.ID, task.ID), design.ID, "设计规则已就绪")
		build = next(owner.ID, task.ID)
		if build.id.TurnID == reserved.AuthorTurnID || !strings.Contains(build.request.Prompt, "设计规则已就绪") {
			t.Fatal("负责人未在预算内收到阶段汇总")
		}
	}
	clock.usage.Store(&reservedBudgetUsage{root: source.ID, pairLimit: scenario == "circuit_open", turnLimit: scenario == "turn_limit"})
	if scenario == "circuit_open" || scenario == "completed" {
		input := domain.ToolDelegateInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "new"}, TaskID: task.ID,
			DelegationInput: domain.DelegationInput{DelegateMemberID: extra.ID, Question: "另派工作"}}
		d := call(build, domain.ToolDelegateWork, "new", input).(domain.WorkDelegation)
		want := "累计运行时长"
		if scenario == "circuit_open" {
			want = "互派次数"
			clock.usage.Store(&reservedBudgetUsage{root: source.ID})
		}
		if d.ID != "" || d.Status != "budget_exhausted" || !strings.Contains(d.Notice, want) {
			t.Fatalf("未按预算拒绝新增委派 %+v", d)
		}
	}
	events, err := f.s.Events().Subscribe(f.ctx, f.scope, "")
	if err != nil {
		t.Fatal(err)
	}
	output := handback(build, "", "游戏入口 game.html 可验收")
	deadline := time.After(12 * time.Second)
	for d := current(); d.TurnID == ""; d = current() {
		if completed && d.Status == "active" {
			break
		}
		if d.Status == "suppressed" {
			if scenario == "turn_limit" || scenario == "circuit_open" {
				if d.WakeupState != domain.WakeupSuppressed || len(d.PrerequisiteReportIDs) != 1 || d.PrerequisiteReportIDs[0] != output.ID {
					t.Fatalf("预排验收未按轮数或熔断限制停止 %+v", d)
				}
				return
			}
			history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{SubareaID: &task.ID, Text: "累计运行时长已达上限"})
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range history.Items {
				if m.ReplyToMessageID == source.ID {
					t.Log(m.Content)
				}
			}
			if err := clock.View(f.ctx, func(r domain.Reader) error {
				batch, err := r.Wakeup(domain.ID(domain.DelegationBatchIDPrefix + string(build.id.TurnID)))
				t.Logf("owner batch state=%q err=%v", batch.State, err)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			t.Fatalf("累计运行 31 分钟后预排验收未启动，负责人无法取得验收结果。status=%s wake=%s owner_report=%s prerequisites=%v dependency_failure=%q", d.Status, d.WakeupState, output.ID, d.PrerequisiteReportIDs, d.DependencyFailure)
		}
		select {
		case <-events:
		case <-deadline:
			t.Fatalf("负责人就绪后未领取验收 %+v", d)
		}
	}
	if scenario == "turn_limit" || scenario == "circuit_open" {
		t.Fatalf("预约豁免绕过轮数或熔断 %+v", current())
	}
	check := next(qa.ID, task.ID)
	if d := current(); d.DeliveryID != reserved.DeliveryID || d.TurnID != check.id.TurnID || !strings.Contains(check.request.Prompt, output.Report) {
		t.Fatalf("验收未复用原投递或未收到负责人产出 %+v", d)
	}
	waitForSettlement := func(run rootBudgetRun) {
		t.Helper()
		for {
			finished, err := f.s.AgentRun(f.ctx, run.id.TurnID)
			if err != nil {
				t.Fatal(err)
			}
			if finished.State == domain.RunSucceeded {
				return
			}
			select {
			case run := <-ready:
				acknowledge(run)
			case <-events:
			case <-deadline:
				t.Fatalf("运行未结算 %s", finished.State)
			}
		}
	}
	if interim {
		d := current()
		if len(d.PrerequisiteReportIDs) != 2 || d.PrerequisiteReportIDs[1] != output.ID || output.AuthorTurnID == d.AuthorTurnID {
			t.Fatal("阶段交回未绑定到原先登记的验收")
		}
		clock.usage.Store(&reservedBudgetUsage{root: source.ID, turnLimit: true})
		check.finish <- "本轮结束，未正式交回"
		waitForSettlement(check)
		latest, err := f.s.Task(f.ctx, f.scope, task.ID)
		if err != nil || latest.Status != domain.TaskPartial || latest.CompletedAttemptID != "" {
			t.Fatalf("轮数用尽且验收没有交回，负责人阶段报告导致误完成，状态 %s 完成尝试 %s 错误 %v", latest.Status, latest.CompletedAttemptID, err)
		}
		return
	}
	var report domain.WorkReport
	switch scenario {
	case "missing_report":
		check.finish <- "未正式交回"
	case "failed_after_report":
		handback(check, queued.ID, "验收报告已写入但本轮失败")
	default:
		report = handback(check, queued.ID, "已验证游戏可正常启动")
	}
	summary := next(owner.ID, task.ID)
	if report.ID != "" && !strings.Contains(summary.request.Prompt, report.Report) {
		t.Fatal("负责人未收到预排验收的交回")
	}
	if b := promptBudget(t, summary.request); b == nil || b.SharedRuntimeSecondsLeft != 0 {
		t.Fatalf("汇总不应重置协作时长预算 %+v", b)
	}
	if scenario == "final_report" {
		input := domain.ToolHandbackInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "final"}, TaskID: task.ID,
			HandbackInput: domain.HandbackInput{Outcome: domain.TaskCompleted, Report: "游戏已交付，验收已通过"}}
		final := call(summary, domain.ToolHandbackWork, "final", input).(domain.WorkReport)
		if err := clock.View(f.ctx, func(r domain.Reader) error {
			wakes, err := r.PendingChatWakeups(f.scope, admin.ID, 10)
			if err != nil {
				return err
			}
			if len(wakes) != 0 || final.DeliveryID != "" {
				t.Fatalf("例外汇总交回后新派管理员，待启动 %d 次，投递 %s", len(wakes), final.DeliveryID)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		summary.finish <- input.Report
		waitForSettlement(summary)
		latest, err := f.s.Task(f.ctx, f.scope, task.ID)
		if err != nil || latest.Status != domain.TaskCompleted || latest.CompletedAttemptID != summary.id.AttemptID {
			t.Fatalf("正式交回未完成任务 %s %v", latest.Status, err)
		}
		saved, err := f.s.WorkReport(f.ctx, f.scope, task.ID, final.ID)
		if err != nil || saved.Report != input.Report || saved.CoordinatorMemberID != admin.ID || saved.Outcome != domain.TaskCompleted {
			t.Fatalf("任务报告不可见 %+v %v", saved, err)
		}
		f.message(t, domain.MessageInput{Content: "查阅已完成的游戏验收结果", RecipientMemberIDs: []domain.ID{admin.ID}}, csvKey("query"))
		query := next(admin.ID, "")
		result := call(query, domain.ToolReadTaskProgress, "progress", domain.ToolReadTaskProgressInput{TaskID: task.ID, ReportID: final.ID}).(domain.ToolReadTaskProgressResult)
		if result.ReportID != final.ID || result.LatestReport != input.Report || result.Status != domain.TaskCompleted {
			t.Fatalf("管理员未读到正式交回 %+v", result)
		}
		runs, err := f.s.AgentRuns(f.ctx, f.scope, "", domain.PageQuery{})
		if err != nil || len(runs.Items) != 5 {
			t.Fatalf("含独立用户查询应只有五轮，实际为 %d，错误 %v", len(runs.Items), err)
		}
		query.finish <- "已查阅"
		return
	}
	if completed {
		summary.finish <- "已汇总验收"
		want := domain.TaskPartial
		if scenario == "completed" {
			want = domain.TaskCompleted
		}
		for {
			finished, err := f.s.AgentRun(f.ctx, summary.id.TurnID)
			if err != nil {
				t.Fatal(err)
			}
			if finished.State == domain.RunSucceeded && notices == 1 {
				latest, err := f.s.Task(f.ctx, f.scope, task.ID)
				if err != nil || latest.Status != want {
					t.Fatalf("验收后任务状态 %s，期望 %s，错误 %v", latest.Status, want, err)
				}
				reports, err := f.s.WorkReports(f.ctx, f.scope, task.ID, domain.PageQuery{})
				if err != nil {
					t.Fatal(err)
				}
				owners := 0
				for _, r := range reports.Items {
					if r.DelegationID == "" {
						owners++
						if r.ID != output.ID || r.Outcome != domain.TaskCompleted {
							t.Fatal("负责人正式交回被替换")
						}
					}
				}
				if owners != 1 {
					t.Fatalf("重复或缺失正式交回，收到 %d 份", owners)
				}
				return
			}
			select {
			case run := <-ready:
				acknowledge(run)
			case <-events:
			case <-deadline:
				t.Fatalf("缺少汇总或正式交回，汇总状态 %s，通知 %d 次", finished.State, notices)
			}
		}
	}
	invite := domain.ToolSendMessageInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "invite"}, Content: "请补充测试", RecipientMemberIDs: []domain.ID{extra.ID}}
	msg := call(summary, domain.ToolSendMessage, "invite", invite).(domain.MessageResult)
	if len(msg.Deliveries) != 0 || len(msg.DeliveryOutcomes) != 1 || msg.DeliveryOutcomes[0].Status != domain.DeliveryOutcomeBudgetExhausted {
		t.Fatalf("预算到期仍允许追加邀请，或未说明预算限制 %+v", msg)
	}
	more := domain.ToolDelegateInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "more"}, TaskID: task.ID,
		DelegationInput: domain.DelegationInput{DelegateMemberID: extra.ID, Question: "追加兼容性测试"}}
	if d := call(summary, domain.ToolDelegateWork, "more", more).(domain.WorkDelegation); d.ID != "" || d.Status != "budget_exhausted" {
		t.Fatalf("预算到期仍允许追加委派 %+v", d)
	}
	summary.finish <- "已汇总验收"
}
