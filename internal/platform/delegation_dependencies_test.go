package platform_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestDelegationPrerequisites(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	tester := f.member(t, "验收成员", domain.Permanent)
	first := toolResponse[domain.WorkDelegation](t, f.tool(owner, domain.MemberMCPPath, "delegate_work",
		fmt.Sprintf(`{"idempotency_key":"design","task_id":%q,"delegate_member_id":%q,"question":"制作设计稿"}`, f.task.ID, f.child.ID)))
	design := f.next(t)
	args := fmt.Sprintf(`{"idempotency_key":"review","task_id":%q,"delegate_member_id":%q,"question":"验证设计稿","depends_on":[%q]}`, f.task.ID, tester.ID, first.ID)
	review := toolResponse[domain.WorkDelegation](t, f.tool(owner, domain.MemberMCPPath, "delegate_work", args))
	if review.Status != "waiting_dependencies" || review.ID == "" || review.DeliveryID == "" {
		t.Fatalf("依赖未满足时错误调度 %+v", review)
	}
	duplicate := toolResponse[domain.WorkDelegation](t, f.tool(owner, domain.MemberMCPPath, "delegate_work", args))
	if review.ID != duplicate.ID {
		t.Fatal("重试生成新委派")
	}
	progress := toolResponse[domain.ToolReadTaskProgressResult](t, f.tool(owner, domain.MemberMCPPath, "read_task_progress", fmt.Sprintf(`{"task_id":%q}`, f.task.ID)))
	if !slices.ContainsFunc(progress.Delegations, func(d domain.WorkDelegation) bool {
		return d.ID == review.ID && d.State == domain.DelegationWaiting && slices.Equal(d.DependsOn, []domain.ID{first.ID})
	}) {
		t.Fatal("协作进度未反映等待中的委派及其前序工作")
	}
	assertWithheld := func() {
		t.Helper()
		if err := f.db.View(f.ctx, func(r domain.Reader) error {
			q, err := r.WakeupQueue(100, domain.Wakeup{})
			if err != nil {
				return err
			}
			for _, w := range q {
				if w.DeliveryID == review.DeliveryID {
					t.Fatal("等待中的委派出现在可认领队列")
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	assertWithheld()
	r := toolResponse[domain.WorkReport](t, f.tool(design, domain.MemberMCPPath, "handback_work",
		fmt.Sprintf(`{"idempotency_key":"done","task_id":%q,"delegation_id":%q,"report":"设计稿按单栏排版"}`, f.task.ID, first.ID)))
	assertWithheld()
	close(design.release)
	next := f.next(t)
	if next.identity.MemberID != tester.ID || next.identity.TaskID != f.task.ID || !strings.Contains(next.request.Prompt, string(r.ID)) || !strings.Contains(next.request.Prompt, "设计稿按单栏排版") {
		t.Fatalf("未按依赖启动或不可见上游交回 %v", next.identity)
	}
	reports, err := f.s.Delegations(f.ctx, f.scope, f.task.ID, domain.PageQuery{})
	if err != nil || len(reports.Items) != 2 {
		t.Fatalf("委派未去重 %+v %v", reports, err)
	}
}

func TestDelegationDependencyFailure(t *testing.T) {
	for _, outcome := range []domain.RunState{domain.RunFailed, domain.RunAborted, domain.RunSucceeded} {
		t.Run(string(outcome), func(t *testing.T) {
			f := collaborationSetup(t, false)
			owner := f.next(t)
			tester := f.member(t, "验收成员", domain.Permanent)
			first, err := f.s.DelegateWork(f.ctx, f.scope, f.task.ID, domain.DelegationInput{DelegateMemberID: f.child.ID, Question: "准备样本"}, key("source"))
			if err != nil {
				t.Fatal(err)
			}
			source := f.next(t)
			body := fmt.Sprintf(`{"delegate_member_id":%q,"question":"核验样本","depends_on":[%q]}`, tester.ID, first.ID)
			review := response[domain.WorkDelegation](t, f.request("POST", f.path()+"/delegations", body, "review", ""), http.StatusCreated)
			if outcome != domain.RunSucceeded {
				toolResponse[domain.WorkReport](t, f.tool(source, domain.MemberMCPPath, "handback_work",
					fmt.Sprintf(`{"idempotency_key":"report","task_id":%q,"delegation_id":%q,"report":"尚未验证的样本"}`, f.task.ID, first.ID)))
			}
			close(owner.release)
			source.outcome <- outcome
			summary := f.next(t)
			if summary.identity.MemberID != f.owner.ID || !strings.Contains(summary.request.Prompt, "依赖") {
				t.Fatalf("缺少上游失败反馈 %v", summary.identity)
			}
			page, err := f.s.Delegations(f.ctx, f.scope, f.task.ID, domain.PageQuery{})
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range page.Items {
				if d.ID == review.ID && d.Status == "suppressed" && d.ExecutionState == "" && strings.Contains(d.Notice, "依赖") {
					return
				}
			}
			t.Fatalf("无效上游仍能唤醒下游 %+v", page)
		})
	}
}

func TestSplitWorkWaitsForOwnerOutput(t *testing.T) {
	f := csvFixtureWithLimit(t, "", 1)
	admin := f.member(t, "管理员", domain.Permanent)
	owner := f.member(t, "开发成员", domain.Permanent)
	design := f.member(t, "策划成员", domain.Permanent)
	tester := f.member(t, "测试成员", domain.Permanent)
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{DefaultChatMemberID: &admin.ID}, csvKey("default")); err != nil {
		t.Fatal(err)
	}
	ready := collectBudgetRuns(f)
	source := f.message(t, domain.MessageInput{Content: "请开发网页游戏并测试"}, csvKey("request")).Message
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	next := func(member domain.ID) rootBudgetRun {
		t.Helper()
		select {
		case run := <-ready:
			if run.id.MemberID != member {
				t.Fatalf("期望成员 %s，实际 %v", member, run.id)
			}
			return run
		case <-time.After(12 * time.Second):
			t.Fatalf("缺少 %s 的执行", member)
			return rootBudgetRun{}
		}
	}
	chat := next(admin.ID)
	assign := func(name string, id domain.ID, dependencies ...domain.ID) domain.MessageResult {
		t.Helper()
		input := domain.ToolCreateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: name}, SourceMessageID: source.ID, AssigneeMemberID: id, Title: name, DependsOn: dependencies}
		out, err := f.s.CallMemberTool(f.ctx, chat.id, domain.MemberCall{Name: domain.ToolCreateTask, Input: input, PayloadSHA256: csvKey(name).PayloadSHA256})
		if err != nil {
			t.Fatal(err)
		}
		return out.(domain.MessageResult)
	}
	task := assign("开发游戏并验收", owner.ID).Task
	first := assign("设计规则", design.ID).Delegation
	if first == nil || first.Status != "queued" || first.ID == "" {
		t.Fatalf("前序排队请求缺少稳定标识 %+v", first)
	}
	last := assign("运行游戏并验收", tester.ID, first.ID, "owner").Delegation
	if last == nil || last.ID == "" {
		t.Fatalf("测试委派丢失 %+v", last)
	}
	chat.finish <- "分工完成"
	start := next(owner.ID)
	start.finish <- "等待设计稿"
	handback := func(run rootBudgetRun, id domain.ID, report string, output bool) {
		t.Helper()
		input := domain.ToolHandbackInput{ToolWrite: domain.ToolWrite{IdempotencyKey: report}, TaskID: task.ID, DelegationID: id, HandbackInput: domain.HandbackInput{Report: report, ReadyForDependents: output}}
		if _, err := f.s.CallMemberTool(f.ctx, run.id, domain.MemberCall{Name: domain.ToolHandbackWork, Input: input, PayloadSHA256: csvKey(report).PayloadSHA256}); err != nil {
			t.Fatal(err)
		}
		run.finish <- report
	}
	handback(next(design.ID), first.ID, "按单键操作设计", false)
	build := next(owner.ID)
	if !strings.Contains(build.request.Prompt, "按单键操作设计") || !strings.Contains(build.request.Prompt, "ready_for_dependents") {
		t.Fatal("负责人未收到设计结果或下游就绪要求")
	}
	handback(build, "", "游戏入口 game.html，已可测试", true)
	check := next(tester.ID)
	if !strings.Contains(check.request.Prompt, "game.html") || !strings.Contains(check.request.Prompt, "按单键操作设计") || !strings.Contains(check.request.Prompt, string(last.ID)) {
		t.Fatal("下游缺少负责人或先行委派交回")
	}
	handback(check, last.ID, "游戏验收记录", false)
	summary := next(owner.ID)
	if !strings.Contains(summary.request.Prompt, "游戏验收记录") {
		t.Fatal("负责人未收到迟到结果")
	}
}

func TestDelegationDependencyScopeAndOwnerSignal(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	tester := f.member(t, "交付检查", domain.Permanent)
	for i, ids := range [][]domain.ID{{""}, {"other-task"}, {"owner", "owner"}} {
		_, err := f.s.DelegateWork(f.ctx, f.scope, f.task.ID, domain.DelegationInput{DelegateMemberID: tester.ID, Question: "不能进入执行", DependsOn: ids}, key(fmt.Sprint("invalid-", i)))
		if !errors.Is(err, domain.Invalid) || !strings.Contains(err.Error(), "depends_on") {
			t.Fatalf("无效依赖未被拒绝 %v", err)
		}
	}
	d, err := f.s.DelegateWork(f.ctx, f.scope, f.task.ID, domain.DelegationInput{DelegateMemberID: tester.ID, Question: "核验可用交付", DependsOn: []domain.ID{"owner"}}, key("review"))
	if err != nil || d.Status != domain.DelegationWaiting {
		t.Fatalf("登记失败 %+v %v", d, err)
	}
	if _, err := f.s.HandbackWork(f.ctx, f.scope, f.task.ID, domain.HandbackInput{Report: "缺少授权", Outcome: domain.TaskBlocked, ReadyForDependents: true}, key("invalid-report")); !errors.Is(err, domain.Invalid) {
		t.Fatalf("受阻报告不能确认就绪 %v", err)
	}
	close(owner.release)
	follow := f.next(t)
	if follow.identity.MemberID != f.owner.ID || !strings.Contains(follow.request.Prompt, "正在等待负责人产出") {
		t.Fatalf("未先唤醒负责人 %v", follow.identity)
	}
	close(follow.release)
	notice := f.next(t)
	if notice.identity.MemberID != f.owner.ID || !strings.Contains(notice.request.Prompt, "未确认产出可用") {
		t.Fatalf("缺少不满足依赖的明确结论 %v", notice.identity)
	}
	page, err := f.s.Delegations(f.ctx, f.scope, f.task.ID, domain.PageQuery{})
	if err != nil || len(page.Items) != 1 || page.Items[0].Status != "suppressed" || page.Items[0].ExecutionState != "" {
		t.Fatalf("缺少正式交回时仍派工 %+v %v", page, err)
	}
}

func TestDelegationLateReportReachesOwner(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	second := f.member(t, "版本检查", domain.Permanent)
	if _, err := f.s.DelegateWork(f.ctx, f.scope, f.task.ID, domain.DelegationInput{DelegateMemberID: f.child.ID, Question: "准备样本"}, key("first")); err != nil {
		t.Fatal(err)
	}
	early := f.next(t)
	d, err := f.s.DelegateWork(f.ctx, f.scope, f.task.ID, domain.DelegationInput{DelegateMemberID: second.ID, Question: "复核原始版本"}, key("second"))
	if err != nil {
		t.Fatal(err)
	}
	close(owner.release)
	late := f.next(t)
	early.outcome <- domain.RunFailed
	first := f.next(t)
	if first.identity.MemberID != f.owner.ID || !strings.Contains(first.request.Prompt, "至少一项执行失败") {
		t.Fatal("缺少首个失败的通知")
	}
	close(first.release)
	f.waitForSettled(t, first.identity.TurnID)
	report := toolResponse[domain.WorkReport](t, f.tool(late, domain.MemberMCPPath, "handback_work", fmt.Sprintf(`{"idempotency_key":"late","task_id":%q,"delegation_id":%q,"report":"迟到的版本核验记录"}`, f.task.ID, d.ID)))
	close(late.release)
	summary := f.next(t)
	if summary.identity.MemberID != f.owner.ID || !strings.Contains(summary.request.Prompt, string(report.ID)) || !strings.Contains(summary.request.Prompt, "迟到的版本核验记录") {
		t.Fatalf("迟到的报告未反馈负责人 %v", summary.identity)
	}
	runs, err := f.s.AgentRuns(f.ctx, f.scope, f.owner.ID, domain.PageQuery{})
	if err != nil || len(runs.Items) != 3 {
		t.Fatalf("汇总重复 %+v %v", runs, err)
	}
}

func TestDelegationPausedRestartConcurrentRelease(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	consoleQuestion(t, f.fixture, owner.identity, f.task.ID, "是否增加独立样本？", "extra")
	close(owner.release)
	f.waitForSettled(t, owner.identity.TurnID)
	second := f.member(t, "数据检查", domain.Permanent)
	final := f.member(t, "结果汇总", domain.Permanent)
	if _, err := f.s.SetTaskPause(f.ctx, f.scope, f.task.ID, true, key("hold")); err != nil {
		t.Fatal(err)
	}
	delegate := func(m domain.Member, depends ...domain.ID) domain.WorkDelegation {
		t.Helper()
		d, err := f.s.DelegateWork(f.ctx, f.scope, f.task.ID, domain.DelegationInput{DelegateMemberID: m.ID, Question: m.Name, DependsOn: depends}, key(m.Name))
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	a, b := delegate(f.child), delegate(second)
	c := delegate(final, a.ID, b.ID)
	reopenFixture(t, &f.fixture)
	ready := make(chan taskRun, 4)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return domain.ExecutionReceipt{}, err
		}
		step := taskRun{identity: id, request: req, release: make(chan struct{})}
		ready <- step
		select {
		case <-ctx.Done():
			return domain.ExecutionReceipt{}, ctx.Err()
		case <-step.release:
		}
		end := time.Now().UTC()
		return domain.ExecutionReceipt{Process: process, AcceptedAt: &at, FinishedAt: &end, State: domain.RunSucceeded}, nil
	}
	f.running = ready
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	page, err := f.s.Delegations(f.ctx, f.scope, f.task.ID, domain.PageQuery{})
	if err != nil || len(page.Items) != 3 {
		t.Fatalf("恢复后分工错误 %+v %v", page, err)
	}
	for _, job := range page.Items {
		if job.ExecutionState != "" || job.ID == c.ID && (job.Status != domain.DelegationWaiting || !slices.Equal(job.DependsOn, []domain.ID{a.ID, b.ID})) {
			t.Fatalf("暂停期间被错误调度 %+v", job)
		}
	}
	if _, err := f.s.SetTaskPause(f.ctx, f.scope, f.task.ID, false, key("release")); err != nil {
		t.Fatal(err)
	}
	workers := []taskRun{f.next(t), f.next(t)}
	jobs := map[domain.ID]domain.ID{f.child.ID: a.ID, second.ID: b.ID}
	for _, r := range workers {
		d := jobs[r.identity.MemberID]
		if d == "" {
			t.Fatalf("并发分工未满足前置条件 %v", r.identity)
		}
		in := domain.ToolHandbackInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "done"}, TaskID: f.task.ID, DelegationID: d, HandbackInput: domain.HandbackInput{Report: "检查完成"}}
		if _, err := f.s.CallMemberTool(f.ctx, r.identity, domain.MemberCall{Name: domain.ToolHandbackWork, Input: in, PayloadSHA256: key(string(d)).PayloadSHA256}); err != nil {
			t.Fatal(err)
		}
	}
	close(workers[0].release)
	close(workers[1].release)
	last := f.next(t)
	if last.identity.MemberID != final.ID || !strings.Contains(last.request.Prompt, string(a.ID)) || !strings.Contains(last.request.Prompt, string(b.ID)) {
		t.Fatalf("汇总没有同时拿到两个交回 %v", last.identity)
	}
	runs, err := f.s.AgentRuns(f.ctx, f.scope, final.ID, domain.PageQuery{})
	if err != nil || len(runs.Items) != 1 {
		t.Fatalf("重启后重复派工 %v %v", runs, err)
	}
}

func TestMessageCannotBypassWaitingDelegation(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	d, err := f.s.DelegateWork(f.ctx, f.scope, f.task.ID, domain.DelegationInput{DelegateMemberID: f.child.ID, Question: "验收版本", DependsOn: []domain.ID{domain.OwnerPrerequisite}}, key("verify"))
	if err != nil || d.State != domain.DelegationWaiting {
		t.Fatalf("未进入依赖等待 %+v %v", d, err)
	}
	blocked := func(outcomes []domain.RecipientDeliveryOutcome) bool {
		return slices.ContainsFunc(outcomes, func(o domain.RecipientDeliveryOutcome) bool {
			return o.RecipientMemberID == f.child.ID && o.Status == domain.DeliveryOutcomeTaskStateDisallowed && o.DeliveryID == "" && strings.Contains(o.Reason, "等待依赖")
		})
	}
	peer, err := budgetedDiscussionPost(f.fixture, owner.identity, "peer", "当前版本可以测试了吗？", f.child.ID)
	if err != nil || !blocked(peer.DeliveryOutcomes) || len(peer.Deliveries) != 0 {
		t.Fatalf("成员消息绕过等待或无明确原因 %+v %v", peer, err)
	}
	user := f.message(t, domain.MessageInput{SubareaID: f.task.ID, Content: "验收到哪了？", RecipientMemberIDs: []domain.ID{f.child.ID}}, key("user"))
	route := routeMessage(t, f.fixture, user.Message.ID, domain.MessageRouteUnavailable).Route
	if !blocked(route.DeliveryOutcomes) || len(route.RecipientMemberIDs) != 0 {
		t.Fatalf("子区消息绕过等待 %+v", route)
	}
	mixed := f.message(t, domain.MessageInput{SubareaID: f.task.ID, Content: "你们的进度如何？", RecipientMemberIDs: []domain.ID{f.child.ID, f.coordinator.ID}}, key("mixed"))
	route = routeMessage(t, f.fixture, mixed.Message.ID, domain.MessageRouteResolved).Route
	if !blocked(route.DeliveryOutcomes) || !slices.Equal(route.RecipientMemberIDs, []domain.ID{f.coordinator.ID}) {
		t.Fatalf("部分送达未按成员区分 %+v", route)
	}
	active := f.next(t)
	if active.identity.MemberID != f.coordinator.ID {
		t.Fatal("等待依赖的成员被普通消息提前拉起")
	}
	close(active.release)
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		pending, err := r.PendingChatWakeups(f.scope, f.child.ID, 10)
		if len(pending) != 0 {
			t.Fatal("等待成员生成额外的聊天唤醒")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.message(t, domain.MessageInput{Content: "另问一个独立问题", RecipientMemberIDs: []domain.ID{f.child.ID}}, key("unrelated"))
	chat := f.next(t)
	if chat.identity.MemberID != f.child.ID || chat.identity.TaskID != "" || !strings.Contains(chat.request.Prompt, "另问一个独立问题") {
		t.Fatal("误拦截无关的频道聊天")
	}
}

func TestHandoverHoldsDelegationSummaryUntilDismissed(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	d, err := f.s.DelegateWork(f.ctx, f.scope, f.task.ID, domain.DelegationInput{DelegateMemberID: f.child.ID, Question: "核对已交付字段"}, key("check"))
	if err != nil {
		t.Fatal(err)
	}
	child := f.next(t)
	f.message(t, domain.MessageInput{TaskID: f.task.ID, Content: "请接手修改", RecipientMemberIDs: []domain.ID{f.coordinator.ID}}, key("transfer"))
	var transfer domain.Decision
	waitFor(t, func() bool {
		page, err := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{})
		if err != nil || len(page.Items) != 1 {
			return false
		}
		transfer = page.Items[0]
		return transfer.Kind == domain.HandoverDecision && transfer.TaskID == f.task.ID
	})
	report := toolResponse[domain.WorkReport](t, f.tool(child, domain.MemberMCPPath, "handback_work", fmt.Sprintf(`{"idempotency_key":"checked","task_id":%q,"delegation_id":%q,"report":"字段核验通过"}`, f.task.ID, d.ID)))
	close(owner.release)
	close(child.release)
	f.waitForSettled(t, owner.identity.TurnID)
	f.waitForSettled(t, child.identity.TurnID)
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		id := domain.ID(domain.DelegationBatchIDPrefix + string(owner.identity.TurnID))
		wake, err := r.Wakeup(id)
		if err != nil || wake.State != domain.WakeupPending {
			t.Fatalf("交接待确认时原负责人不应启动汇总 %+v %v", wake, err)
		}
		ready, err := r.WakeupQueue(100, domain.Wakeup{})
		if slices.ContainsFunc(ready, func(w domain.Wakeup) bool { return w.ID == id }) {
			t.Fatal("交接待确认时汇总仍可认领")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	keep := slices.IndexFunc(transfer.Question.Options, func(option domain.DecisionOption) bool { return option.Effect == "dismiss" })
	if keep < 0 {
		t.Fatal("缺少保持原负责人的处理选项")
	}
	if _, err := f.s.AnswerDecision(f.ctx, transfer.ID, domain.AnswerInput{Version: transfer.Version, OptionIndex: &keep}, key("keep")); err != nil {
		t.Fatal(err)
	}
	summary := f.next(t)
	if summary.identity.MemberID != f.owner.ID || !strings.Contains(summary.request.Prompt, string(report.ID)) {
		t.Fatal("拒绝交接后原负责人未收到汇总")
	}
}
