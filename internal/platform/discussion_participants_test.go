package platform_test

import (
	"errors"
	"testing"

	"agentworkspace/internal/domain"
)

func TestDiscussionInvitesFourPeersAndContinuesAmongParticipants(t *testing.T) {
	f := newFixture(t)
	f.serviceConfig.MaxActive = 5
	reopenFixture(t, &f)
	lead := f.member(t, "接话人", domain.Permanent)
	a := f.member(t, "客户端", domain.Permanent)
	b := f.member(t, "服务端", domain.Permanent)
	c := f.member(t, "架构", domain.Permanent)
	d := f.member(t, "运维", domain.Permanent)
	extra := f.member(t, "第六人", domain.Permanent)
	setChatDefault(t, f, lead.ID, "choose")
	scope := budgetedDiscussionChannel(t, f, 8)
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.message(t, domain.MessageInput{Content: "改动接口的风险有哪些？"}, key("topic"))
	run := takeDispatchedDiscussionRuns(t, f, ready, lead)[lead.ID]
	const discarded = "超额邀请不能部分送达"
	if _, err := budgetedDiscussionPost(f, run.id, "too many", discarded, a.ID, b.ID, c.ID, d.ID, extra.ID); !errors.Is(err, domain.Invalid) {
		t.Fatalf("一次邀请五人应退回给接话人，收到 %v", err)
	}
	invite := func() domain.MessageResult {
		return mustBudgetedDiscussionPost(t, f, run, "invite", "我倾向于按版本发布，能保留旧调用方。", a.ID, b.ID, c.ID, d.ID, a.ID)
	}
	opening := invite()
	checkBudgetedDiscussionAudience(t, opening, a.ID, b.ID, c.ID, d.ID)
	if replay := invite(); replay.Message.ID != opening.Message.ID {
		t.Fatal("重试产生了另一条邀请")
	}
	peers := takeDispatchedDiscussionRuns(t, f, ready, a, b, c, d)
	run.finish <- ""
	if _, err := budgetedDiscussionPost(f, peers[d.ID].id, "sixth", discarded, lead.ID, extra.ID); !errors.Is(err, domain.Invalid) {
		t.Fatalf("满员后邀请新人应失败，收到 %v", err)
	}
	response := mustBudgetedDiscussionPost(t, f, peers[d.ID], "question", "保留两个版本会增加运维成本，旧版多久能下线？", lead.ID)
	checkBudgetedDiscussionAudience(t, response, lead.ID)
	peers[d.ID].finish <- ""
	leader := takeDispatchedDiscussionRuns(t, f, ready, lead)[lead.ID]
	const conclusion = "建议保留一个版本周期。"
	leader.finish <- conclusion
	peers[a.ID].finish <- "客户端可以在一个周期内切换。"
	peers[b.ID].finish <- "服务端可同时支持两个版本。"
	peers[c.ID].finish <- "模块边界不需要调整。"
	continued := awaitProjectReceipt(t, f, leader.id.TurnID)
	if continued.ID == run.id.TurnID || continued.MemberID != lead.ID || continued.State != domain.RunSucceeded || continued.Receipt.Text != conclusion {
		t.Fatal("接话人没有在新轮次完成答复")
	}
	awaitBudgetedDiscussionLedger(t, f, opening.Message, 5)
	page, err := f.s.History(f.ctx, scope, domain.HistoryQuery{Text: discarded})
	if err != nil || len(page.Items) != 0 {
		t.Fatalf("未送达的邀请出现在历史中 %v %v", page.Items, err)
	}
}

func TestDiscussionSharesLastSeatAcrossConcurrentBranchesAfterRestart(t *testing.T) {
	f := newFixture(t)
	a := f.member(t, "第一位", domain.Permanent)
	b := f.member(t, "第二位", domain.Permanent)
	c := f.member(t, "第三位", domain.Permanent)
	d := f.member(t, "第四位", domain.Permanent)
	e := f.member(t, "候选甲", domain.Permanent)
	g := f.member(t, "候选乙", domain.Permanent)
	budgetedDiscussionChannel(t, f, 8)
	root := f.routedMessage(t, domain.MessageInput{Content: "请评估各个方案", RecipientMemberIDs: []domain.ID{a.ID, b.ID, c.ID, d.ID}}, key("group"), fixtureRouteSpec{})
	checkBudgetedDiscussionAudience(t, root, a.ID, b.ID, c.ID, d.ID)
	f.serviceConfig.MaxActive = 4
	reopenFixture(t, &f)
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	peers := takeDispatchedDiscussionRuns(t, f, ready, a, b, c, d)
	type reply struct {
		post   domain.MessageResult
		err    error
		target domain.Member
	}
	start := make(chan struct{})
	replies := make(chan reply, 2)
	for _, pair := range [][2]domain.Member{{a, e}, {b, g}} {
		go func() {
			<-start
			actor, target := pair[0], pair[1]
			got, err := budgetedDiscussionPost(f, peers[actor.ID].id, "invite", target.Name+" 对替代方案有什么意见？", target.ID)
			replies <- reply{got, err, target}
		}()
	}
	close(start)
	var winner domain.Member
	for range 2 {
		result := <-replies
		if errors.Is(result.err, domain.Invalid) {
			continue
		}
		if result.err != nil || winner.ID != "" {
			t.Fatalf("最后一个名额分配不唯一 %v %v", result.post.Deliveries, result.err)
		}
		winner = result.target
		checkBudgetedDiscussionAudience(t, result.post, winner.ID)
	}
	if winner.ID == "" {
		t.Fatal("无人获得最后一个名额")
	}
	for _, run := range peers {
		run.finish <- ""
	}
	takeDispatchedDiscussionRuns(t, f, ready, winner)[winner.ID].finish <- "替代方案需要迁移所有历史数据。"
	awaitBudgetedDiscussionLedger(t, f, root.Message, 5)
}

func TestDiscussionPreservesUserSelectedGroup(t *testing.T) {
	f := newFixture(t)
	budgetedDiscussionChannel(t, f, 8)
	var selected []domain.ID
	for _, name := range []string{"甲", "乙", "丙", "丁", "戊", "己"} {
		selected = append(selected, f.member(t, name, domain.Permanent).ID)
	}
	root := f.routedMessage(t, domain.MessageInput{Content: "请六位评估这个方案", RecipientMemberIDs: selected}, key("explicit"), fixtureRouteSpec{})
	checkBudgetedDiscussionAudience(t, root, selected...)
}

func TestDiscussionStopsWithoutPublishingCoordination(t *testing.T) {
	for _, tc := range []struct {
		reason       string
		hops, budget int
	}{{"定向唤醒次数已达上限", 2, 1}, {"讨论接力已达上限", 1, 4}} {
		t.Run(tc.reason, func(t *testing.T) {
			f := newFixture(t)
			a := f.member(t, "接话人", domain.Permanent)
			b := f.member(t, "工程师", domain.Permanent)
			p := domain.PolicyInput{Enabled: true, MaxInviteHops: tc.hops, DiscussionBudget: tc.budget, CoordinatorMemberID: a.ID}
			if _, err := f.s.SavePolicy(f.ctx, f.scope, p, key("policy")); err != nil {
				t.Fatal(err)
			}
			ready := budgetedDiscussionProvider(f)
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			f.message(t, domain.MessageInput{Content: "如何降低维护成本？"}, key("topic"))
			first := takeBudgetedDiscussionRuns(t, ready, f.scope, a)[a.ID]
			opening := mustBudgetedDiscussionPost(t, f, first, "open", "建议合并重复服务。", b.ID)
			first.finish <- ""
			peer := takeBudgetedDiscussionRuns(t, ready, f.scope, b)[b.ID]
			answer := mustBudgetedDiscussionPost(t, f, peer, "answer", "先统一接口能减少迁移成本。", a.ID)
			checkBudgetedDiscussionAudience(t, answer)
			peer.finish <- ""
			awaitBudgetedDiscussionLedger(t, f, opening.Message, 1)
			history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
			if err != nil || len(history.Items) != 3 {
				t.Fatalf("历史中应只有原话和两条观点 %v %v", history.Items, err)
			}
			inbox, err := f.s.InboxMessages(f.ctx, f.scope, "", false, domain.PageQuery{})
			if err != nil || len(inbox.Items) != 2 {
				t.Fatalf("未读中应只有两条观点 %v %v", inbox.Items, err)
			}
			matches, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{Text: tc.reason})
			if err != nil || len(matches.Items) != 0 {
				t.Fatalf("历史搜索检出了内部状态 %v %v", matches.Items, err)
			}
			if err := f.db.View(f.ctx, func(r domain.Reader) error {
				results, err := r.ChannelHistory(f.scope, domain.ToolReadHistoryInput{Query: tc.reason})
				if len(results.Items) != 0 {
					t.Errorf("成员检索返回了内部状态 %v", results.Items)
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
