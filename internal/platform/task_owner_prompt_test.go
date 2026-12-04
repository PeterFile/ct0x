package platform_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestTaskOwnerPromptUsesCurrentGoalScope(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "样本整理负责人", domain.Permanent)
	const goalText = "按序归档白桦样本"
	task, goal := delegationPromptChat(t, f, owner, goalText)
	a := goal.Scope
	b := f.message(t, domain.MessageInput{Content: "新话题：其他样本", Routing: domain.RoutePublic}, key("other sample topic")).Message.Scope
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	initial := nextRun(t, f.p)
	if !strings.Contains(initial.Prompt, goalText) {
		t.Fatal("initial owner prompt omitted the visible goal")
	}
	first := waitProviderRun(t, f, owner.ID, domain.RunSucceeded)
	if first.Attempt == nil || first.Attempt.TaskID != task.ID || first.Trigger == nil {
		t.Fatalf("chat did not start the owner's task: %+v", first)
	}

	correctFactSource(t, f, goal, b)
	const note = "请再核对样本登记时间"
	input, err := f.s.AddWorkInput(f.ctx, a, task.ID, domain.WorkInput{Content: note}, key("task followup"))
	if err != nil {
		t.Fatal(err)
	}
	req := nextRun(t, f.p)
	var packet struct {
		Scope       domain.Scope     `json:"scope"`
		Pending     []domain.Message `json:"pending"`
		ThreadState struct {
			Facts []domain.ThreadFact `json:"facts"`
		} `json:"thread_state"`
	}
	if err := json.Unmarshal([]byte(req.Prompt), &packet); err != nil || packet.Scope != a || req.NativeSessionID != "" {
		t.Fatalf("task did not rebuild current-topic context after correction: scope %+v, native %q, error %v", packet.Scope, req.NativeSessionID, err)
	}
	if strings.Contains(req.Prompt, goalText) || strings.Contains(req.Prompt, string(goal.ID)) {
		t.Fatalf("ordinary task follow-up received the moved goal: %+v", packet.ThreadState.Facts)
	}
	if !slices.ContainsFunc(packet.Pending, func(m domain.Message) bool { return m.ID == input.SourceMessageID && m.Content == note }) {
		t.Fatalf("ordinary task follow-up omitted its user message: %+v", packet.Pending)
	}
	if !slices.ContainsFunc(packet.ThreadState.Facts, func(fact domain.ThreadFact) bool {
		return fact.Scope == a && fact.TaskID == task.ID && fact.TaskRevision == task.Revision && fact.Kind == domain.ThreadGoal &&
			fact.SourceMessageID == first.Trigger.ID && fact.Content == delegationStartRequest
	}) {
		t.Fatalf("ordinary task follow-up omitted the visible authorizing request: %+v", packet.ThreadState.Facts)
	}
	t.Log("task follow-up kept the authorizing request and new input in a fresh provider context")
}
