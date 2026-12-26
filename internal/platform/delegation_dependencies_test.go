package platform_test

import (
	"encoding/json"
	"fmt"
	"net/http"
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
		body, _ := json.Marshal(map[string]any{"idempotency_key": name, "source_message_id": source.ID, "assignee_member_id": id, "title": name, "depends_on": dependencies})
		var input domain.ToolCreateTaskInput
		if err := json.Unmarshal(body, &input); err != nil {
			t.Fatal(err)
		}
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
		body, _ := json.Marshal(map[string]any{"idempotency_key": report, "task_id": task.ID, "delegation_id": id, "report": report, "ready_for_dependents": output})
		var input domain.ToolHandbackInput
		if err := json.Unmarshal(body, &input); err != nil {
			t.Fatal(err)
		}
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
	next(admin.ID).finish <- "收到"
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
