package platform_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestTaskOwnerPromptFollowsToolAccess(t *testing.T) {
	for _, tc := range []struct {
		name          string
		route         bool
		grants        []domain.ToolName
		ask, delegate bool
	}{
		{"native only", false, nil, true, false},
		{"restricted", true, []domain.ToolName{domain.ToolReadHistory}, false, false},
		{"delegate without messaging", true, []domain.ToolName{domain.ToolDelegateWork}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &statusTestProvider{testProvider: &testProvider{runs: make(chan domain.RunRequest, 1)}}
			f, _, _ := prepareProviderStatusFixture(t, p)
			status := installedProvider
			status.MCPToolRoute = tc.route
			p.selected.Store(status)
			admin := f.member(t, "协调员", domain.Permanent)
			owner, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{
				Name: "负责人", Role: "执行", ProviderID: "test", Lifecycle: domain.Permanent, Tools: tc.grants}, key("owner"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{
				Enabled: true, AllowPreparation: true, DiscussionBudget: 4, CoordinatorMemberID: admin.ID}, key("policy")); err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "核对导出样本", AssigneeMemberID: owner.ID}, key("task")); err != nil {
				t.Fatal(err)
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			req := nextRun(t, f.p)
			turn := readTurn(t, req)
			prompt := req.SystemPrompt + turn.Instructions
			if !strings.Contains(prompt, "original project directory") || !strings.Contains(prompt, "attribute") || !strings.Contains(prompt, "drafts") {
				t.Error("项目交接缺少核对原目录、变更归属或保留草稿的要求")
			}
			if turn.CanAsk != tc.ask || (req.OpenQuestion != nil) != tc.ask || strings.Contains(prompt, "one simple question") != tc.ask || strings.Contains(prompt, "multi-select") {
				t.Error("提问指引和本轮原生或平台提问能力不符")
			}
			if strings.Contains(prompt, "after delegating") != tc.delegate || strings.Contains(prompt, string(admin.ID)) ||
				strings.Contains(prompt, "confirmation tool") != tc.route || strings.Contains(prompt, "awaiting confirmation") == tc.route {
				t.Error("分工、增员或补充要求确认指引和本轮工具不符")
			}
		})
	}
}

func TestTaskOwnerPromptUsesCurrentGoalScope(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "样本整理负责人", domain.Permanent)
	const goalText = "按序归档白桦样本"
	task, goal := delegationPromptChat(t, f, owner, goalText)
	a := goal.Scope
	const noise = "与任务无关的消息"
	finish := make(chan struct{})
	recorder := &testProvider{runs: make(chan domain.RunRequest, 2)}
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		receipt, err := recorder.Run(ctx, req, emit)
		if err != nil {
			return receipt, err
		}
		select {
		case <-ctx.Done():
			return receipt, ctx.Err()
		case <-finish:
			return receipt, nil
		}
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	initial := nextRun(t, f.p)
	type taskPacket struct {
		Scope         domain.Scope     `json:"scope"`
		AfterSequence int64            `json:"after_sequence"`
		Pending       []domain.Message `json:"pending"`
		ContextState  struct {
			Facts []domain.ContextFact `json:"facts"`
		} `json:"context_state"`
	}
	var initialPacket taskPacket
	if err := json.Unmarshal([]byte(initial.Prompt), &initialPacket); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(initialPacket.ContextState.Facts, func(fact domain.ContextFact) bool {
		return fact.Scope == a && fact.TaskID == task.ID && fact.TaskRevision == task.Revision &&
			fact.Kind == domain.FactGoal && strings.Contains(fact.Content, goalText)
	}) {
		t.Fatalf("initial owner prompt omitted its original goal: %+v", initialPacket.ContextState.Facts)
	}
	first := waitProviderRun(t, f, owner.ID, domain.RunRunning)
	if first.Attempt == nil || first.Attempt.TaskID != task.ID || first.Trigger == nil {
		t.Fatalf("chat did not start the owner's task: %+v", first)
	}

	f.message(t, domain.MessageInput{Content: noise, RecipientMemberIDs: []domain.ID{"unavailable-member"}}, key("unrelated discussion"))
	const note = "请再核对样本登记时间"
	input, err := f.s.AddWorkInput(f.ctx, a, task.ID, domain.WorkInput{Content: note}, key("task followup"))
	if err != nil {
		t.Fatal(err)
	}
	close(finish)
	req := nextRun(t, f.p)
	first, err = f.s.AgentRun(f.ctx, first.ID)
	if err != nil || first.State != domain.RunSucceeded {
		t.Fatalf("首轮没有正常结束 %v", err)
	}
	var packet taskPacket
	if err := json.Unmarshal([]byte(req.Prompt), &packet); err != nil || packet.Scope != a {
		t.Fatalf("task did not obtain context for the current lane: scope %+v, native %q, error %v", packet.Scope, req.NativeSessionID, err)
	}
	if strings.Contains(req.Prompt, noise) {
		t.Fatalf("task follow-up received unrelated chat: %s", req.Prompt)
	}
	if !slices.ContainsFunc(packet.Pending, func(m domain.Message) bool { return m.ID == input.SourceMessageID && m.Content == note }) {
		t.Fatalf("ordinary task follow-up omitted its user message: %+v", packet.Pending)
	}
	if first.Receipt == nil || first.Receipt.NativeSessionID == "" || req.NativeSessionID != first.Receipt.NativeSessionID ||
		packet.AfterSequence == 0 || len(packet.ContextState.Facts) != 0 {
		t.Fatalf("task follow-up did not append to the confirmed initial context: session=%q, after=%d, facts=%+v",
			req.NativeSessionID, packet.AfterSequence, packet.ContextState.Facts)
	}
	t.Log("owner first received the original goal and resumed that native session with only the new task input")
}
