package platform_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

func TestBudgetedDiscussionRechecksPolicyAtGatedProcessBind(t *testing.T) {
	f := newFixture(t)
	b := f.member(t, "等待启动的成员甲", domain.Permanent)
	c := f.member(t, "等待启动的成员乙", domain.Permanent)
	budgetedDiscussionChannel(t, f, 3)
	if _, err := f.s.ReprobeProviders(f.ctx); err != nil {
		t.Fatal(err)
	}
	root := f.routedMessage(t, domain.MessageInput{Content: "请两位一起讨论方案", RecipientMemberIDs: []domain.ID{b.ID, c.ID}},
		key("pending gated discussion"), fixtureRouteSpec{})
	checkBudgetedDiscussionAudience(t, root, b.ID, c.ID)

	updated := domain.PolicyInput{Enabled: true, DiscussionBudget: 3, MaxInviteHops: 2}
	bindings := bindAfterPolicyChange(t, f, updated)
	for _, member := range []domain.ID{b.ID, c.ID} {
		if err := bindings[member]; !errors.Is(err, domain.Forbidden) {
			t.Fatalf("obsolete policy permitted gated startup: %v", err)
		}
	}
	awaitBudgetedDiscussionLedger(t, f, root.Message, 2)
}

func TestIndependentRepliesRecheckPolicyAtGatedProcessBind(t *testing.T) {
	f := newFixture(t)
	b := f.member(t, "保留资格", domain.Permanent)
	c := f.member(t, "撤销资格", domain.Permanent)
	budgetedDiscussionChannel(t, f, 3)
	root := f.routedMessage(t, domain.MessageInput{Content: "请两位分别核对方案", RecipientMemberIDs: []domain.ID{b.ID, c.ID}},
		key("pending independent replies"), fixtureRouteSpec{})
	checkBudgetedDiscussionAudience(t, root, b.ID, c.ID)
	updated := domain.PolicyInput{Enabled: true, DiscussionBudget: 3, MaxInviteHops: 2, AllowedWorkerIDs: []domain.ID{b.ID}}
	bindings := bindAfterPolicyChange(t, f, updated)
	if err, ok := bindings[b.ID]; !ok || err != nil {
		t.Fatalf("仍有资格的独立成员未获准启动 %v", err)
	}
	if err := bindings[c.ID]; !errors.Is(err, domain.Forbidden) {
		t.Fatalf("已撤销资格的独立成员仍获准启动 %v", err)
	}
}

func bindAfterPolicyChange(t *testing.T, f fixture, updated domain.PolicyInput) map[domain.ID]error {
	t.Helper()
	type binding struct {
		session domain.ID
		err     error
	}
	release := make(chan struct{})
	bindResults := make(chan binding, 2)
	f.p.run = func(ctx context.Context, req domain.RunRequest, bind func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		select {
		case <-ctx.Done():
			return domain.ExecutionReceipt{State: domain.RunNotStarted}, ctx.Err()
		case <-release:
		}
		err := bind(domain.ProviderEvent{Process: &process})
		bindResults <- binding{req.SessionID, err}
		return domain.ExecutionReceipt{State: domain.RunNotStarted}, err
	}
	gated := &crashLaunchProvider{testProvider: f.p, stubBoot: launchStubBoot}
	service, err := platform.New(platform.Config{DataDir: t.TempDir(), MaxActive: 2}, f.db, gated)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := service.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := service.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	nextRun(t, f.p)
	nextRun(t, f.p)

	members := make(map[domain.ID]domain.ID)
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		turns, err := r.ActiveTurns()
		if err != nil {
			return err
		}
		if len(turns) != 2 {
			t.Fatalf("expected two gated turns, got %d", len(turns))
		}
		for _, turn := range turns {
			members[turn.SessionID] = turn.MemberID
			if turn.Process.PID != 0 || !strings.HasSuffix(turn.Process.BootID, launchStubBoot) {
				t.Fatalf("missing boot-only launch identity: %+v", turn.Process)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := service.SavePolicy(f.ctx, f.scope, updated, key("revise policy before launch binding")); err != nil {
		t.Fatal(err)
	}
	close(release)
	results := make(map[domain.ID]error)
	for range 2 {
		result := <-bindResults
		results[members[result.session]] = result.err
	}
	return results
}

func TestDefaultDiscussionRechecksPolicyBeforeReply(t *testing.T) {
	f := newFixture(t)
	a, b := f.member(t, "接话人", domain.Permanent), f.member(t, "被邀成员", domain.Permanent)
	setChatDefault(t, f, a.ID, "choose")
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.message(t, domain.MessageInput{Content: "请征求同事的意见"}, key("request"))
	actor := takeBudgetedDiscussionRuns(t, ready, f.scope, a)[a.ID]
	invite := mustBudgetedDiscussionPost(t, f, actor, "invite", "请你确认", b.ID)
	actor.finish <- ""
	guest := takeBudgetedDiscussionRuns(t, ready, f.scope, b)[b.ID]
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Enabled: true, MaxInviteHops: 2, DiscussionBudget: 4}, key("first policy")); err != nil {
		t.Fatal(err)
	}
	if _, err := budgetedDiscussionPost(f, guest.id, "old reply", "请再看看", a.ID); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("无策略时发出的邀请跨越策略变更 %v", err)
	}
	guest.finish <- ""
	awaitBudgetedDiscussionLedger(t, f, invite.Message, 1)
}

func TestReplacedAdministratorCannotActFromExistingTurn(t *testing.T) {
	f := newFixture(t)
	a, b := f.member(t, "原管理员", domain.Permanent), f.member(t, "新管理员", domain.Permanent)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{CoordinatorMemberID: a.ID, Enabled: true, AllowPreparation: true, DiscussionBudget: 4, AllowZeroMemberCreate: true, DefaultProviderID: "test"}, key("setup")); err != nil {
		t.Fatal(err)
	}
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.message(t, domain.MessageInput{Content: "请安排协作"}, key("request"))
	run := takeBudgetedDiscussionRuns(t, ready, f.scope, a)[a.ID]
	create := func(what string) error {
		in := domain.ToolCreateMemberInput{ToolWrite: domain.ToolWrite{IdempotencyKey: what}, Name: what}
		_, err := f.s.CallMemberTool(f.ctx, run.id, domain.MemberCall{Name: domain.ToolCreateMember, Input: in, PayloadSHA256: key(what).PayloadSHA256})
		return err
	}
	if err := create("改选前"); err != nil {
		t.Fatal(err)
	}
	setChatDefault(t, f, b.ID, "change")
	if err := create("改选后"); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("旧管理员仍可增员 %v", err)
	}
	run.finish <- ""
	members, err := f.s.Members(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(members.Items) != 3 {
		t.Fatalf("增员数量错误 %+v %v", members, err)
	}
}
