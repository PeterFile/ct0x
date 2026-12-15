package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestTaskGoalAloneDoesNotGrantAuthority(t *testing.T) {
	f := newFixture(t)
	if _, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "   "}, key("blank goal")); !errors.Is(err, domain.Invalid) {
		t.Fatalf("空白目标应被拒绝，得到 %v", err)
	}
	task, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "核对导出字段"}, key("title only"))
	if err != nil {
		t.Fatal(err)
	}
	saved, err := f.s.Task(f.ctx, f.scope, task.ID)
	if err != nil || saved.Title != "核对导出字段" || saved.Requirement != "" || saved.Assignment != nil || saved.Mandate != nil {
		t.Fatalf("只填目标应只登记任务，得到 %+v，错误 %v", saved, err)
	}
}

func TestExplicitChatWorkNeedsNoSupplementalRequirement(t *testing.T) {
	f := newFixture(t)
	worker := f.member(t, "导出开发", domain.Permanent)
	out := f.routedMessage(t, domain.MessageInput{Content: "请开始执行导出字段核对。"}, key("start by goal"),
		fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: "核对导出字段", SpeakerNames: []string{worker.Name}})
	if out.Task == nil || out.Decision != nil || out.Task.Requirement != "" {
		t.Fatalf("明确开工无需补充要求，得到 %+v", out)
	}
	saved, err := f.s.Task(f.ctx, f.scope, out.Task.ID)
	if err != nil || saved.Mandate == nil || saved.Mandate.OriginMessageID != out.Message.ID ||
		saved.Mandate.AuthorityKind != domain.ExplicitAuthority || saved.Mandate.Requirement != "" ||
		len(saved.Mandate.GrantIDs) != 0 || saved.AssigneeMemberID != worker.ID {
		t.Fatalf("应仅按这次原话授权文字任务，得到 %+v，错误 %v", saved, err)
	}
}

func TestRoutedTaskTextSnapshotsCurrentRequirement(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "样本报告负责人", domain.Permanent)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.ReadOnlyCollab, Enabled: true, AllowAutoText: true, AllowPreparation: true}, key("source policy")); err != nil {
		t.Fatal(err)
	}
	const requirement = "每项都要能追溯到原始记录"
	const goal = "整理样本登记表"
	out := f.routedMessage(t, domain.MessageInput{
		Content: "请整理样本。" + requirement,
	}, key("current message requirement"), fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: goal, RequirementQuote: requirement, SpeakerNames: []string{owner.Name}})
	if out.Task == nil || out.Task.Requirement != requirement || !strings.Contains(out.Task.Description, "目标摘要："+goal) {
		t.Fatalf("missing task text snapshot: %+v", out)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		origin, err := r.TaskTextOrigin(f.scope, out.Task.ID)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(origin.TaskTextSources)
		if err != nil || !strings.Contains(string(raw), `"requirement_message_id":"`+string(out.Message.ID)+`"`) ||
			!strings.Contains(string(raw), `"requirement_quote":"`+requirement+`"`) || strings.Contains(string(raw), `"acceptance`) {
			t.Fatalf("补充要求未保留原话来源 %s %v", raw, err)
		}
		if origin.GoalSummary != goal || origin.RequirementMessageID != out.Message.ID ||
			origin.RequirementRevision != out.Message.Sequence || origin.RequirementQuote != requirement {
			t.Errorf("source record did not bind the current local user's message: %+v", origin)
		}
		task, err := r.Task(f.scope, out.Task.ID)
		if err != nil {
			return err
		}
		if task.Mandate == nil || task.Mandate.Requirement != requirement || task.Mandate.Description != out.Task.Description {
			t.Errorf("mandate lost task text snapshot: %+v", task.Mandate)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRoutedTaskTextExcludesOtherChannelAndAgentSources(t *testing.T) {
	const quote = "其他话题的内部审批原话"
	const memberQuote = "Agent 建议的补充要求"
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
			Workspace:   routeproposal.Workspace{Need: routeproposal.NoWorkspaceNeed, Target: routeproposal.NoTarget, Limit: routeproposal.Unchanged},
			Requirement: &routeproposal.SupplementalRequirement{MessageID: selected.ID, Quote: selected.Content},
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
	foreign := foreignFixture.message(t, domain.MessageInput{Content: quote}, key("foreign requirement")).Message
	var member domain.Message
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		var err error
		member, err = tx.InsertMessage(domain.Message{ID: "member-requirement", Scope: current, SenderID: owner.ID,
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
			t.Fatalf("untrusted requirement %d survived engine snapshot validation: %+v", i, out)
		}
	}
}
