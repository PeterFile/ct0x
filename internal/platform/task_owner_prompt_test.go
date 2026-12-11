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
	const noise = "与任务无关的消息"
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

	f.message(t, domain.MessageInput{Content: noise, RecipientMemberIDs: []domain.ID{"unavailable-member"}}, key("unrelated discussion"))
	const note = "请再核对样本登记时间"
	input, err := f.s.AddWorkInput(f.ctx, a, task.ID, domain.WorkInput{Content: note}, key("task followup"))
	if err != nil {
		t.Fatal(err)
	}
	req := nextRun(t, f.p)
	var packet struct {
		Scope        domain.Scope     `json:"scope"`
		Pending      []domain.Message `json:"pending"`
		ContextState struct {
			Facts []domain.ContextFact `json:"facts"`
		} `json:"context_state"`
	}
	if err := json.Unmarshal([]byte(req.Prompt), &packet); err != nil || packet.Scope != a {
		t.Fatalf("task did not obtain context for the current lane: scope %+v, native %q, error %v", packet.Scope, req.NativeSessionID, err)
	}
	if strings.Contains(req.Prompt, noise) {
		t.Fatalf("task follow-up received unrelated chat: %s", req.Prompt)
	}
	if !slices.ContainsFunc(packet.Pending, func(m domain.Message) bool { return m.ID == input.SourceMessageID && m.Content == note }) {
		t.Fatalf("ordinary task follow-up omitted its user message: %+v", packet.Pending)
	}
	if !slices.ContainsFunc(packet.ContextState.Facts, func(fact domain.ContextFact) bool {
		return fact.Scope == a && fact.TaskID == task.ID && fact.TaskRevision == task.Revision && fact.Kind == domain.FactGoal &&
			strings.Contains(fact.Content, goalText)
	}) {
		t.Fatalf("task follow-up omitted its original goal: %+v", packet.ContextState.Facts)
	}
	t.Log("task follow-up kept the original goal and new input")
}
