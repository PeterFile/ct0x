package platform_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
)

func promptBudget(t *testing.T, req domain.RunRequest) *contextpack.CollaborationBudget {
	t.Helper()
	var packet struct {
		Budget *contextpack.CollaborationBudget `json:"collaboration_budget"`
	}
	if err := json.Unmarshal([]byte(req.Prompt), &packet); err != nil {
		t.Fatal(err)
	}
	return packet.Budget
}

func TestDiscussionBudgetInPrompt(t *testing.T) {
	f := newFixture(t)
	lead := f.member(t, "接话人", domain.Permanent)
	peer := f.member(t, "工程师", domain.Permanent)
	setChatDefault(t, f, lead.ID, "lead")
	scope := budgetedDiscussionChannel(t, f, 2)
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.message(t, domain.MessageInput{Content: "你们讨论一下导出格式"}, key("discuss"))
	for i, member := range []domain.Member{lead, peer, lead} {
		run := takeBudgetedDiscussionRuns(t, ready, scope, member)[member.ID]
		budget := promptBudget(t, run.request)
		if budget == nil || budget.DiscussionHopsLeft == nil || *budget.DiscussionHopsLeft != 2-i ||
			budget.DirectedWakeupsLeft != 2-i || budget.NewTurnsLeft != 7-i ||
			budget.SharedRuntimeSecondsLeft <= 0 || budget.SharedRuntimeSecondsLeft > 1800 {
			t.Fatalf("第 %d 轮协作余量不符 %v", i+1, budget)
		}
		if budget.TaskDelegationsLeft != nil || budget.DelegationDepthLeft != nil {
			t.Fatal("讨论中出现任务委派余量")
		}
		switch i {
		case 0:
			mustBudgetedDiscussionPost(t, f, run, "ask", "建议保留旧列，日期如何处理？", peer.ID)
		case 1:
			mustBudgetedDiscussionPost(t, f, run, "respond", "日期可用原格式。需支持空值吗？", lead.ID)
		}
		run.finish <- "保留原格式。"
	}
	f.message(t, domain.MessageInput{Content: "今天有什么进展？"}, key("ordinary"))
	ordinary := takeBudgetedDiscussionRuns(t, ready, scope, lead)[lead.ID]
	if got := promptBudget(t, ordinary.request); got != nil {
		t.Fatalf("普通聊天出现讨论余量 %v", got)
	}
	ordinary.finish <- "没有更新。"
}

func TestDelegationBudgetInResumedPrompt(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	budget := promptBudget(t, owner.request)
	if budget == nil || budget.TaskDelegationsLeft == nil || *budget.TaskDelegationsLeft != 4 ||
		budget.DelegationDepthLeft == nil || *budget.DelegationDepthLeft != 1 || budget.DirectedWakeupsLeft != 4 {
		t.Fatalf("委派前协作余量不符 %v", budget)
	}
	work, err := f.s.DelegateWork(f.ctx, f.scope, f.task.ID, domain.DelegationInput{DelegateMemberID: f.child.ID, Question: "复核样本"}, key("delegate"))
	if err != nil {
		t.Fatal(err)
	}
	child := f.next(t)
	if strings.Contains(child.request.Prompt, `"collaboration_budget"`) {
		t.Fatal("只能回交报告的受托成员不应看到委派余量")
	}
	close(owner.release)
	f.waitForSettled(t, owner.identity.TurnID)
	args := fmt.Sprintf(`{"idempotency_key":"done","task_id":%q,"delegation_id":%q,"report":"已复核样本"}`, f.task.ID, work.ID)
	toolResponse[domain.WorkReport](t, f.tool(child, domain.MemberMCPPath, "handback_work", args))
	close(child.release)
	resumed := f.next(t)
	defer close(resumed.release)
	budget = promptBudget(t, resumed.request)
	if resumed.request.NativeSessionID == "" || resumed.request.SessionID != owner.request.SessionID ||
		budget == nil || budget.TaskDelegationsLeft == nil || *budget.TaskDelegationsLeft != 3 || budget.DirectedWakeupsLeft != 3 || budget.NewTurnsLeft != 5 {
		t.Fatalf("委派交回后续接时没有刷新协作余量 %v", budget)
	}
}
