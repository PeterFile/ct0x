package platform_test

import (
	"errors"
	"slices"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func permanentWrite(t *testing.T, f fixture, topic string, grant domain.WorkspaceGrant, route fixtureRouteSpec) domain.MessageResult {
	t.Helper()
	r := f.routedMessage(t, domain.MessageInput{Content: "请修改文件 " + topic + "。只把验收内容写入给定目录。",
		RecipientMemberIDs: []domain.ID{grant.MemberID}}, key("initial "+topic), route)
	if r.Decision == nil {
		t.Fatalf("no authorization preview: %+v", r)
	}
	grantDecisionChoice(t, r.Decision, grant)
	i := slices.IndexFunc(r.Decision.Question.Options, func(o domain.DecisionOption) bool {
		return o.Effect == "authorize" && o.MemberID == grant.MemberID && o.GrantID == grant.ID
	})
	if i < 0 {
		t.Fatalf("no authorizing option for the directory: %+v", r.Decision.Question.Options)
	}
	answered, err := f.s.AnswerDecision(f.ctx, r.Decision.ID, domain.AnswerInput{Version: r.Decision.Version, OptionIndex: &i}, key("allow "+topic))
	if err != nil || answered.Status != domain.DecisionAnswered {
		t.Fatalf("answer %+v: %v", answered, err)
	}
	return r
}

func writeGrant(t *testing.T, f fixture, member domain.ID, id string) domain.WorkspaceGrant {
	t.Helper()
	g, err := f.s.SaveGrant(f.ctx, f.scope, "", domain.GrantInput{MemberID: member, Root: t.TempDir(), Scope: domain.ReadWrite}, key(id))
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestPolicyChangeWithdrawsPendingDecisionWithoutChangingSource(t *testing.T) {
	f := newFixture(t)
	ch, err := f.s.CreateChannel(f.ctx, f.scope.ProjectID, domain.ChannelInput{Name: "另一频道"}, key("independent policy channel"))
	if err != nil {
		t.Fatal(err)
	}
	control := f
	control.scope.ChannelID = ch.ID
	requestWork := fixtureRouteSpec{Intent: routeproposal.NewWork}
	r := f.routedMessage(t, domain.MessageInput{Content: "请写一份待办核对记录 POL-111。"}, key("ask before policy update"), requestWork)
	if r.Decision == nil {
		t.Fatalf("no decision: %+v", r)
	}
	unrelated := control.routedMessage(t, domain.MessageInput{Content: "请写一份另一频道的记录 POL-112。"}, key("unrelated question"), requestWork)
	if unrelated.Decision == nil {
		t.Fatalf("no control decision: %+v", unrelated)
	}
	if _, err := f.s.SavePolicy(f.ctx, r.Message.Scope, domain.PolicyInput{Tier: domain.ReadOnlyCollab}, key("replace policy")); err != nil {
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
