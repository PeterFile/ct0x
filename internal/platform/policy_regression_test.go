package platform_test

import (
	"context"
	"errors"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestPolicyChangeWithdrawsPendingDecisionWithoutChangingSource(t *testing.T) {
	f, _ := routedFixture(t, testMessageRouter(func(context.Context, routeproposal.Request) (routeproposal.Proposal, error) {
		return routeproposal.Proposal{Intent: routeproposal.NewWork, GoalSummary: "撰写核对记录"}, nil
	}))
	ch, err := f.s.CreateChannel(f.ctx, f.scope.ProjectID, domain.ChannelInput{Name: "另一频道"}, key("independent policy channel"))
	if err != nil {
		t.Fatal(err)
	}
	control := f
	control.scope.ChannelID = ch.ID
	for _, channel := range []fixture{f, control} {
		channel.member(t, "撰写人甲", domain.Permanent)
		channel.member(t, "撰写人乙", domain.Permanent)
	}
	r := f.routedMessage(t, domain.MessageInput{Content: "请写一份待办核对记录 POL-111。"}, key("ask before policy update"), fixtureRouteSpec{})
	if r.Decision == nil || r.Decision.Question.Action != domain.ChooseOwner {
		t.Fatalf("no decision: %+v", r)
	}
	unrelated := control.routedMessage(t, domain.MessageInput{Content: "请写一份另一频道的记录 POL-112。"}, key("unrelated question"), fixtureRouteSpec{})
	if unrelated.Decision == nil || unrelated.Decision.Question.Action != domain.ChooseOwner {
		t.Fatalf("no control decision: %+v", unrelated)
	}
	if _, err := f.s.SavePolicy(f.ctx, r.Message.Scope, domain.PolicyInput{}, key("replace policy")); err != nil {
		t.Fatal(err)
	}
	choice := 0
	_, err = f.s.AnswerDecision(f.ctx, r.Decision.ID, domain.AnswerInput{Version: r.Decision.Version, OptionIndex: &choice}, key("answer stale card"))
	if !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("stale answer returned %v", err)
	}
	page, err := f.s.PendingDecisions(f.ctx, domain.Scope{}, domain.PageQuery{Limit: 1})
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != unrelated.Decision.ID || page.NextCursor != "" {
		t.Fatalf("inbox retains a stale item or loses a current one: %+v: %v", page, err)
	}
	if err := f.db.View(f.ctx, func(tx domain.Reader) error {
		d, err := tx.Decision(r.Decision.ID)
		if err == nil && (d.SourceMessageID != r.Message.ID || d.Status != domain.DecisionWithdrawn || d.AnswerID != "" || d.WithdrawnAt == nil) {
			t.Fatalf("retired decision lost origin or has an answer: %+v", d)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
