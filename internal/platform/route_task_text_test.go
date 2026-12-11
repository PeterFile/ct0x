package platform_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestRoutedTaskTextSnapshotsCurrentUserCriterion(t *testing.T) {
	f, owner, _, scope, _ := verifierSourceFixture(t, true)
	const criterion = "每项都要能追溯到原始记录"
	const goal = "整理样本登记表"
	out := f.routedMessage(t, domain.MessageInput{
		Content: "请整理样本。验收：" + criterion, RecipientMemberIDs: []domain.ID{owner.ID},
	}, key("current message criterion"), fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: goal, AcceptanceQuote: criterion})
	if out.Task == nil || out.Task.Acceptance != criterion || !strings.Contains(out.Task.Description, "目标摘要："+goal) {
		t.Fatalf("missing task text snapshot: %+v", out)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		origin, err := r.TaskTextOrigin(scope, out.Task.ID)
		if err != nil {
			return err
		}
		if origin.GoalSummary != goal || origin.AcceptanceMessageID != out.Message.ID || origin.AcceptanceQuote != criterion {
			t.Errorf("source record did not bind the current local user's message: %+v", origin)
		}
		task, err := r.Task(scope, out.Task.ID)
		if err != nil {
			return err
		}
		if task.Mandate == nil || task.Mandate.Acceptance != criterion || task.Mandate.Description != out.Task.Description {
			t.Errorf("mandate lost task text snapshot: %+v", task.Mandate)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRoutedTaskTextExcludesOtherChannelAndAgentSources(t *testing.T) {
	const quote = "其他话题的内部审批原话"
	const memberQuote = "Agent 提议使用的验收策略"
	var selected domain.Message
	f := newFixtureWithRouter(t, testMessageRouter(func(_ context.Context, req routeproposal.Request) (routeproposal.Proposal, error) {
		var input struct {
			TextSources   json.RawMessage `json:"text_sources"`
			RecentContext json.RawMessage `json:"recent_context"`
		}
		if err := json.Unmarshal([]byte(req.Prompt()), &input); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(req.Prompt(), quote) || strings.Contains(string(input.TextSources), memberQuote) ||
			!strings.Contains(string(input.RecentContext), memberQuote) {
			t.Errorf("router did not separate semantic context from local-user sources: %s", req.Prompt())
		}
		return routeproposal.Proposal{
			Intent: routeproposal.NewWork, GoalSummary: "生成本话题报表",
			Workspace:  routeproposal.Workspace{Need: routeproposal.NoWorkspaceNeed, Target: routeproposal.NoTarget, Limit: routeproposal.Unchanged},
			Acceptance: &routeproposal.AcceptanceCriterion{MessageID: selected.ID, Quote: selected.Content},
		}, nil
	}), "")
	owner := f.member(t, "任务执行者", domain.Permanent)
	current := f.scope
	other, err := f.s.CreateChannel(f.ctx, f.scope.ProjectID, domain.ChannelInput{Name: "其他频道"}, key("text scope other"))
	if err != nil {
		t.Fatal(err)
	}
	foreignFixture := f
	foreignFixture.scope.ChannelID = other.ID
	foreign := foreignFixture.message(t, domain.MessageInput{Content: quote}, key("foreign criterion")).Message
	var member domain.Message
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		var err error
		member, err = tx.InsertMessage(domain.Message{ID: "member-criterion", Scope: current, SenderID: owner.ID,
			SourceKind: domain.SourceMember, Content: memberQuote, CreatedAt: foreign.CreatedAt})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.ReadOnlyCollab, Enabled: true, AllowAutoText: true}, key("text scope policy")); err != nil {
		t.Fatal(err)
	}
	for i, source := range []domain.Message{foreign, member} {
		selected = source
		out := f.routedMessage(t, domain.MessageInput{Content: "请按这次要求汇总"}, key("untrusted "+string(source.ID)), fixtureRouteSpec{Intent: routeproposal.NewWork})
		if out.Task != nil || out.Decision != nil || out.Message.Route == nil || out.Message.Route.Status != domain.MessageRouteUnavailable {
			t.Fatalf("untrusted criterion %d survived engine snapshot validation: %+v", i, out)
		}
	}
}
