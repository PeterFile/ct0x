package platform_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

type reservedBudgetStore struct {
	domain.Store
	elapsedRoot atomic.Pointer[domain.ID]
}

type reservedBudgetReader struct {
	domain.Reader
	elapsedRoot *domain.ID
}

func (r reservedBudgetReader) RootBudgetUsage(scope domain.Scope, root, actor, recipient domain.ID, at time.Time) (domain.RootBudgetUsage, error) {
	usage, err := r.Reader.RootBudgetUsage(scope, root, actor, recipient, at)
	if r.elapsedRoot != nil && *r.elapsedRoot == root {
		usage.RunTime += 31 * time.Minute
	}
	return usage, err
}

type reservedBudgetTx struct {
	domain.Transaction
	elapsedRoot *domain.ID
}

func (tx reservedBudgetTx) RootBudgetUsage(scope domain.Scope, root, actor, recipient domain.ID, at time.Time) (domain.RootBudgetUsage, error) {
	return reservedBudgetReader{tx.Transaction, tx.elapsedRoot}.RootBudgetUsage(scope, root, actor, recipient, at)
}

func (s *reservedBudgetStore) View(ctx context.Context, fn func(domain.Reader) error) error {
	return s.Store.View(ctx, func(r domain.Reader) error {
		return fn(reservedBudgetReader{r, s.elapsedRoot.Load()})
	})
}

func (s *reservedBudgetStore) Update(ctx context.Context, fn func(domain.Transaction) error) error {
	return s.Store.Update(ctx, func(tx domain.Transaction) error {
		return fn(reservedBudgetTx{tx, s.elapsedRoot.Load()})
	})
}

func TestReservedOwnerDependentSplitSurvivesElapsedBudget(t *testing.T) {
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
	source := f.message(t, domain.MessageInput{Content: "请开发网页游戏并测试"}, csvKey("request")).Message
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	next := func(member, task domain.ID) rootBudgetRun {
		t.Helper()
		select {
		case run := <-ready:
			if run.id.MemberID != member || run.id.TaskID != task {
				t.Fatalf("期望 %s 执行 %s，实际 %s 执行 %s", member, task, run.id.MemberID, run.id.TaskID)
			}
			return run
		case <-time.After(12 * time.Second):
			t.Fatalf("缺少 %s 对 %s 的执行", member, task)
			return rootBudgetRun{}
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
	queued := assign("验收游戏", qa.ID, domain.OwnerPrerequisite).Delegation
	if task == nil || queued == nil || queued.ID == "" || queued.Status != "queued" {
		t.Fatalf("缺少预排分工 %+v %+v", task, queued)
	}
	chat.finish <- "已分工"
	build := next(owner.ID, task.ID)
	current := func() domain.WorkDelegation {
		t.Helper()
		ds, err := f.s.Delegations(f.ctx, f.scope, task.ID, domain.PageQuery{})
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
	clock.elapsedRoot.Store(&source.ID)
	handback := func(run rootBudgetRun, delegation domain.ID, text string) domain.WorkReport {
		t.Helper()
		in := domain.ToolHandbackInput{ToolWrite: domain.ToolWrite{IdempotencyKey: text}, TaskID: task.ID,
			DelegationID: delegation, HandbackInput: domain.HandbackInput{Report: text, ReadyForDependents: delegation == ""}}
		report := call(run, domain.ToolHandbackWork, text, in).(domain.WorkReport)
		run.finish <- text
		return report
	}
	events, err := f.s.Events().Subscribe(f.ctx, f.scope, "")
	if err != nil {
		t.Fatal(err)
	}
	output := handback(build, "", "游戏入口 game.html 可验收")
	deadline := time.After(12 * time.Second)
	for d := current(); d.TurnID == ""; d = current() {
		if d.Status == "suppressed" {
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
	check := next(qa.ID, task.ID)
	if d := current(); d.DeliveryID != reserved.DeliveryID || d.TurnID != check.id.TurnID || !strings.Contains(check.request.Prompt, output.Report) {
		t.Fatalf("验收未复用原投递或未收到负责人产出 %+v", d)
	}
	report := handback(check, queued.ID, "已验证游戏可正常启动")
	summary := next(owner.ID, task.ID)
	if !strings.Contains(summary.request.Prompt, report.Report) {
		t.Fatal("负责人未收到预排验收的交回")
	}
	if b := promptBudget(t, summary.request); b == nil || b.SharedRuntimeSecondsLeft != 0 {
		t.Fatalf("汇总不应重置协作时长预算 %+v", b)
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
