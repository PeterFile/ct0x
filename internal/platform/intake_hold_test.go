package platform_test

import (
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestHoldWorkStructuredMentionDeliversWithoutAdmittingWork(t *testing.T) {
	f := newFixture(t)
	owner, other := f.member(t, "负责人", domain.Permanent), f.member(t, "旁听者", domain.Permanent)
	goal := f.message(t, domain.MessageInput{Content: "目标：校验导出表头", Routing: domain.RoutePublic}, key("hold goal")).Message
	content := "先不要执行。@旁听者 只是正文里的名字。"
	in := domain.MessageInput{ThreadID: goal.ThreadID, Content: content, Routing: domain.RouteDirect, RecipientMemberIDs: []domain.ID{owner.ID, owner.ID}}
	held := f.message(t, in, key("held with mention"))
	retry := f.message(t, in, key("held with mention"))
	if len(held.Deliveries) != 1 || len(retry.Deliveries) != 1 {
		t.Fatalf("explicit and retried mention produced %d and %d deliveries, want one durable delivery", len(held.Deliveries), len(retry.Deliveries))
	}
	delivery := held.Deliveries[0]
	if held.Message.ID != retry.Message.ID || delivery.ID != retry.Deliveries[0].ID || delivery.MessageID != held.Message.ID || delivery.RecipientMemberID != owner.ID {
		t.Error("the stable recipient, message or delivery was lost on retry")
	}
	if held.Task != nil || held.Decision != nil {
		t.Error("a request to hold admitted work or opened a decision")
	}
	in.RecipientMemberIDs, in.Routing = nil, domain.RouteDefault
	unaddressed := f.message(t, in, key("held without mention"))
	in.RecipientMemberIDs, in.Routing = []domain.ID{owner.ID}, domain.RoutePublic
	public := f.message(t, in, key("public with mention"))
	for _, m := range []domain.MessageResult{unaddressed, public} {
		if m.Message.ID == "" || len(m.Deliveries) != 0 || m.Task != nil || m.Decision != nil {
			t.Error("a visible hold without a directed route had delivery or work effects")
		}
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		persisted, err := r.Delivery(goal.Scope, delivery.ID)
		if err == nil && (persisted.State != domain.DeliveryQueued || persisted.AckedAt != nil || persisted.RecipientMemberID != owner.ID) {
			t.Error("the persisted delivery did not retain the selected member and queued state")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}

	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	if req := nextRun(t, f.p); !strings.Contains(req.Prompt, content) {
		t.Error("the selected recipient did not receive the hold message")
	}
	waitFor(t, func() bool {
		runs, err := f.s.AgentRuns(f.ctx, goal.Scope, owner.ID, domain.PageQuery{})
		return err == nil && len(runs.Items) == 1 && runs.Items[0].DeliveryID == delivery.ID && runs.Items[0].State == domain.RunSucceeded
	})
	runs, err := f.s.AgentRuns(f.ctx, goal.Scope, other.ID, domain.PageQuery{})
	if err != nil || len(runs.Items) != 0 {
		t.Errorf("the member named in the body received %d runs, error=%v", len(runs.Items), err)
	}
	tasks, err := f.s.Tasks(f.ctx, goal.Scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 0 {
		t.Errorf("hold persisted %d tasks, error=%v", len(tasks.Items), err)
	}
	decisions, err := f.s.PendingDecisions(f.ctx, goal.Scope, domain.PageQuery{})
	if err != nil || len(decisions.Items) != 0 {
		t.Errorf("hold persisted %d decisions, error=%v", len(decisions.Items), err)
	}
}
