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
	scope := f.fixtureTopic(t, topic, topic)
	r := f.routedMessage(t, domain.MessageInput{ThreadID: scope.ThreadID, Content: "请修改文件 " + topic + "。只把验收内容写入给定目录。",
		RecipientMemberIDs: []domain.ID{grant.MemberID}}, key("initial "+topic), route)
	if r.Decision == nil {
		t.Fatalf("no authorization preview: %+v", r)
	}
	grantDecisionChoice(t, r.Decision, grant)
	i := slices.IndexFunc(r.Decision.Question.Options, func(o domain.DecisionOption) bool {
		return o.Effect == "authorize_permanent" && o.MemberID == grant.MemberID && o.GrantID == grant.ID
	})
	if i < 0 {
		t.Fatalf("no ongoing directory authorization: %+v", r.Decision.Question.Options)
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

func TestTopicWriteAuthorizationPinsMemberDirectoryAndVersion(t *testing.T) {
	root := t.TempDir()
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
	member := f.member(t, "目录执行者", domain.Permanent)
	initialGrant := grantDirectoryForRoute(t, f, member.ID, root, "initial directory")
	projectWrite := fixtureRouteSpec{Intent: routeproposal.RequestWork, Need: routeproposal.WorkspaceWrite, Target: routeproposal.CurrentProjectRoot}
	original := permanentWrite(t, f, "POL-100", initialGrant, projectWrite)
	added := writeGrant(t, f, member.ID, "additional directory")
	second := f.routedMessage(t, domain.MessageInput{ThreadID: original.Message.ThreadID, Content: "请修改文件 POL-100。提交第二个文件。",
		RecipientMemberIDs: []domain.ID{member.ID}}, key("second same-topic write"), projectWrite)
	if second.Task == nil || second.Decision != nil || second.Message.ThreadID != original.Message.ThreadID {
		t.Fatalf("same topic should use its authorization without asking again: task=%v decision=%v same_topic=%t", second.Task != nil, second.Decision != nil, second.Message.ThreadID == original.Message.ThreadID)
	}
	work, err := f.s.Task(f.ctx, second.Message.Scope, second.Task.ID)
	if err != nil || work.Mandate == nil || work.Assignment == nil || work.Mandate.AuthorityKind != domain.PolicyAuthority ||
		work.Assignment.MemberID != member.ID || !slices.Equal(work.Mandate.GrantIDs, []domain.ID{initialGrant.ID}) {
		t.Fatalf("second task gained an incorrect grant (new directory %s): %+v: %v", added.ID, work, err)
	}
	other := f.member(t, "不在本授权的成员", domain.Permanent)
	otherGrant := grantDirectoryForRoute(t, f, other.ID, root, "other member grant")
	otherTopic := f.fixtureTopic(t, "POL-101", "unrelated writing topic")
	for _, tt := range []struct {
		name, topic string
		scope       domain.Scope
		grant       domain.WorkspaceGrant
	}{
		{"same member other topic", "POL-101", otherTopic, initialGrant},
		{"same topic other member", "POL-100", original.Message.Scope, otherGrant},
	} {
		r := f.routedMessage(t, domain.MessageInput{ThreadID: tt.scope.ThreadID, Content: "请修改文件 " + tt.topic + "。提交另一个文件。",
			RecipientMemberIDs: []domain.ID{tt.grant.MemberID}}, key(tt.name), projectWrite)
		if r.Task != nil || r.Decision == nil {
			t.Fatalf("%s used an unrelated authorization: %+v", tt.name, r)
		}
		grantDecisionChoice(t, r.Decision, tt.grant)
	}
	if _, err := f.s.RevokeGrant(f.ctx, f.scope, initialGrant.ID, key("revoke directory")); err != nil {
		t.Fatal(err)
	}
	revoked := f.routedMessage(t, domain.MessageInput{ThreadID: original.Message.ThreadID, Content: "请修改文件 POL-100。原授权目录已撤销。",
		RecipientMemberIDs: []domain.ID{member.ID}}, key("after revoke"), projectWrite)
	if revoked.Task != nil || revoked.Decision == nil || len(revoked.Decision.Question.Options) != 1 ||
		revoked.Decision.Question.Options[0].Effect != "dismiss" {
		t.Fatalf("revoked directory authorization fell through to another directory: %+v", revoked)
	}
	addedDirectory := policyDirectoryProposal(added, routeproposal.WorkspaceWrite)
	beforeChange := permanentWrite(t, f, "POL-102", added, addedDirectory)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.ReadOnlyCollab}, key("replace channel policy")); err != nil {
		t.Fatal(err)
	}
	after := f.routedMessage(t, domain.MessageInput{ThreadID: beforeChange.Message.ThreadID, Content: "请修改文件 POL-102。目录还有效，但协作策略已更新。",
		RecipientMemberIDs: []domain.ID{member.ID}}, key("after replace"), addedDirectory)
	if after.Task != nil || after.Decision == nil || after.Message.ThreadID != beforeChange.Message.ThreadID {
		t.Fatalf("outdated authorization survived its base policy: %+v", after)
	}
}

func TestPolicyChangeWithdrawsPendingDecisionWithoutChangingSource(t *testing.T) {
	f := newFixture(t)
	topic := f.fixtureTopic(t, "POL-111", "policy update topic")
	controlTopic := f.fixtureTopic(t, "POL-112", "unrelated decision topic")
	requestWork := fixtureRouteSpec{Intent: routeproposal.RequestWork}
	r := f.routedMessage(t, domain.MessageInput{ThreadID: topic.ThreadID, Content: "请写一份待办核对记录 POL-111。"}, key("ask before policy update"), requestWork)
	if r.Decision == nil {
		t.Fatalf("no decision: %+v", r)
	}
	unrelated := f.routedMessage(t, domain.MessageInput{ThreadID: controlTopic.ThreadID, Content: "请写一份其它话题的记录 POL-112。"}, key("unrelated question"), requestWork)
	if unrelated.Decision == nil {
		t.Fatalf("no control decision: %+v", unrelated)
	}
	if _, err := f.s.SavePolicy(f.ctx, r.Message.Scope, domain.PolicyInput{Tier: domain.ReadOnlyCollab}, key("replace policy")); err != nil {
		t.Fatal(err)
	}
	choice := 0
	_, err := f.s.AnswerDecision(f.ctx, r.Decision.ID, domain.AnswerInput{Version: r.Decision.Version, OptionIndex: &choice}, key("answer stale card"))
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
