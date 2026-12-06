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

func TestRoutedTaskTextSnapshotsCurrentUserCriterion(t *testing.T) {
	f, owner, _, scope, _ := verifierSourceFixture(t, true)
	const criterion = "每项都要能追溯到原始记录"
	const goal = "整理样本登记表"
	out := f.routedMessage(t, domain.MessageInput{
		ThreadID: scope.ThreadID, Content: "请整理样本。验收：" + criterion, RecipientMemberIDs: []domain.ID{owner.ID},
	}, key("current message criterion"), fixtureRouteSpec{Intent: routeproposal.RequestWork, Goal: goal, AcceptanceQuote: criterion})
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

func TestRoutedTaskTextRejectsMoveAndReturnBeforeApproval(t *testing.T) {
	f, owner, _, current, other := verifierSourceFixture(t, false)
	const quote = "报表必须列出原始记录编号"
	criterion := f.message(t, domain.MessageInput{
		ThreadID: current.ThreadID, Content: "验收：" + quote, Routing: domain.RoutePublic,
	}, key("pending criterion")).Message
	out := f.routedMessage(t, domain.MessageInput{
		ThreadID: current.ThreadID, Content: "整理本月单据", RecipientMemberIDs: []domain.ID{owner.ID},
	}, key("pending task"), fixtureRouteSpec{Intent: routeproposal.RequestWork, Goal: "整理单据",
		AcceptanceText: criterion.Content, AcceptanceQuote: quote})
	if out.Task != nil || out.Decision == nil || out.Decision.Question.RequestedTask == nil ||
		out.Decision.Question.RequestedTask.Acceptance != quote {
		t.Fatalf("expected a decision fenced by the criterion: %+v", out)
	}
	correctFactSource(t, f, criterion, other)
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		decision, err := r.Decision(out.Decision.ID)
		if err == nil && decision.Status != domain.DecisionWithdrawn {
			t.Errorf("decision remained open after its original criterion left the topic: %+v", decision)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	back, err := f.s.CorrectThread(f.ctx, f.scope, domain.ThreadCorrectionInput{MessageID: criterion.ID, ThreadID: current.ThreadID}, key("return criterion"))
	if err != nil || back.PreviousThreadID != other.ThreadID || back.ThreadID != current.ThreadID {
		t.Fatalf("could not return the criterion to its topic: %+v, %v", back, err)
	}
	choice := 0
	if _, err := f.s.AnswerDecision(f.ctx, out.Decision.ID, domain.AnswerInput{Version: out.Decision.Version, OptionIndex: &choice}, key("stale criterion approval")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("approval accepted a stale criterion source: %v", err)
	}
	tasks, err := f.s.Tasks(f.ctx, current, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 0 {
		t.Fatalf("stale approval admitted tasks: %+v, %v", tasks, err)
	}
}

func TestRoutedTaskTextExcludesOtherTopicAndAgentSources(t *testing.T) {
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
			Intent: routeproposal.RequestWork, GoalSummary: "生成本话题报表", Topic: routeproposal.Topic{Kind: routeproposal.Timeline},
			Workspace:  routeproposal.Workspace{Need: routeproposal.NoWorkspaceNeed, Target: routeproposal.NoTarget, Limit: routeproposal.Unchanged},
			Acceptance: &routeproposal.AcceptanceCriterion{MessageID: selected.ID, Quote: selected.Content},
		}, nil
	}), "")
	owner := f.member(t, "任务执行者", domain.Permanent)
	current := f.fixtureTopic(t, "当前话题", "text scope current")
	other := f.fixtureTopic(t, "其他话题", "text scope other")
	foreign := f.message(t, domain.MessageInput{ThreadID: other.ThreadID, Content: quote, Routing: domain.RoutePublic}, key("foreign criterion")).Message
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
		out := f.message(t, domain.MessageInput{ThreadID: current.ThreadID, Content: "请按这次要求汇总", RecipientMemberIDs: []domain.ID{owner.ID}}, key("untrusted "+string(source.ID)))
		if out.Task != nil || out.Decision != nil || out.Message.Route == nil || out.Message.Route.Status != domain.MessageRouteUnavailable {
			t.Fatalf("untrusted criterion %d survived engine snapshot validation: %+v", i, out)
		}
	}
}
