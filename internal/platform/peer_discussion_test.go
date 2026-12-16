package platform_test

import (
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/coordination"
	"agentworkspace/internal/domain"
)

func TestPeerDiscussionPublishesOnlyConclusion(t *testing.T) {
	for _, text := range []string{"你们讨论一下当前项目的技术栈", "讨论一下当前项目的技术栈"} {
		t.Run(text, func(t *testing.T) {
			checkQuietDiscussion(t, text)
		})
	}
}

func checkQuietDiscussion(t *testing.T, text string) {
	t.Helper()
	root := directProjectRoot(t)
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
	api := libraryAPI(t, f)
	a := f.member(t, "天然", domain.Permanent)
	b := f.member(t, "科技", domain.Permanent)
	setChatDefault(t, f, a.ID, "choose")
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	source := f.message(t, domain.MessageInput{Content: text}, key("topic"))
	post := func(run budgetedDiscussionRun, target domain.Member, body string) domain.MessageResult {
		t.Helper()
		bus := f.s.Events().(*coordination.Events)
		stream := func(text string) {
			bus.PublishLiveActivity(f.scope, run.id.TurnID, run.id.MemberID, domain.ProviderActivity{Phase: domain.LiveResponding, Text: text})
			for _, frame := range bus.LiveActivityFrames(f.scope, nil) {
				if frame.TurnID == run.id.TurnID && frame.Text != "" {
					t.Errorf("实时展示了后台发言 %q", frame.Text)
				}
			}
		}
		stream("我去问问")
		input := map[string]any{
			"idempotency_key": "contribution", "content": body, "recipient_member_ids": []domain.ID{target.ID},
		}
		if run.id.MemberID == b.ID {
			input["as_reply"] = true
		}
		sent, err := policyMCP[domain.MessageResult](t, api, run.request.MCPToken, domain.ToolSendMessage, input)
		if err != nil {
			t.Fatal(err)
		}
		checkBudgetedDiscussionAudience(t, sent, target.ID)
		repeated, err := policyMCP[domain.MessageResult](t, api, run.request.MCPToken, domain.ToolSendMessage, input)
		if err != nil || repeated.Message.ID != sent.Message.ID {
			t.Fatalf("重试未能取得已有发言 %v", err)
		}
		stream("我已经发给队友。")
		if run.request.CWD != root {
			t.Fatal("讨论成员没有使用同一项目目录")
		}
		for _, rule := range []string{"end your turn", "Never sleep", "poll history", "shell commands"} {
			if !strings.Contains(run.request.SystemPrompt, rule) {
				t.Errorf("讨论成员缺少发言后交出本轮的指引 %q", rule)
			}
		}
		if _, err := budgetedDiscussionPost(f, run.id, "repeat", "我已经发给队友了。"); err == nil {
			t.Error("本轮已送达，不应再次汇报")
		}
		return sent
	}
	first := takeBudgetedDiscussionRuns(t, ready, f.scope, a)[a.ID]
	if _, err := budgetedDiscussionPost(f, first.id, "bad-target", "无效收件人", a.ID); err == nil {
		t.Fatal("允许向自己发送讨论")
	}
	opening := post(first, b, "React 加 Java 能复用现有规则，你怎么看？")
	first.finish <- "我已经把技术栈梳理发给科技了，下面是我的判断，等科技补充后我们再合并结论。"
	peer := takeBudgetedDiscussionRuns(t, ready, f.scope, b)[b.ID]
	authorRun, err := f.s.AgentRun(f.ctx, first.id.TurnID)
	if err != nil || authorRun.Receipt == nil || authorRun.Receipt.FinishedAt == nil {
		t.Fatalf("首位发言者未结束本轮 %v", err)
	}
	peerRun, err := f.s.AgentRun(f.ctx, peer.id.TurnID)
	if err != nil || peerRun.CreatedAt.Before(*authorRun.Receipt.FinishedAt) {
		t.Fatalf("两位成员同时占用项目目录 %v", err)
	}
	if !strings.Contains(peer.request.Prompt, opening.Message.Content) {
		t.Fatal("队友没有收到观点")
	}
	response := post(peer, a, "我同意复用现有规则，建议补测两端一致性。")
	if response.Message.ReplyToMessageID != opening.Message.ID {
		t.Fatal("未接续队友发言")
	}
	peer.finish <- "我已经回了天然。"
	last := takeBudgetedDiscussionRuns(t, ready, f.scope, a)[a.ID]
	if !strings.Contains(last.request.Prompt, response.Message.Content) {
		t.Fatal("发起人没有收到队友观点")
	}
	const decision = "保留现有技术栈，补测两端一致性。"
	last.finish <- decision
	awaitBudgetedDiscussionLedger(t, f, opening.Message, 2)
	page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range page.Items {
		got = append(got, m.Content)
	}
	slices.Reverse(got)
	want := []string{source.Message.Content, decision}
	if !slices.Equal(got, want) {
		t.Fatalf("频道消息 = %q，期望 %q", got, want)
	}
	if page.Items[0].ReplyToMessageID != source.Message.ID {
		t.Fatal("没有引用用户原话发布结论")
	}
	inbox, err := f.s.InboxMessages(f.ctx, f.scope, "", false, domain.PageQuery{})
	if err != nil || len(inbox.Items) != 1 || inbox.Items[0].ID != page.Items[0].ID {
		t.Fatalf("后台讨论产生了额外未读消息 %+v %v", inbox, err)
	}
	for _, text := range []string{"React 加 Java", "我同意复用现有规则", "等科技补充"} {
		matches, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{Text: text})
		if err != nil || len(matches.Items) > 0 {
			t.Errorf("搜索命中后台消息 %q %v", text, err)
		}
	}
	for _, turn := range []domain.ID{first.id.TurnID, peer.id.TurnID} {
		run, err := f.s.AgentRun(f.ctx, turn)
		if err != nil || run.Reply != nil || run.ReplyMessageID != "" || len(run.Messages) != 0 || run.Receipt == nil || run.Receipt.Text != "" {
			t.Errorf("后台讨论出现在公开答复中 %s %v", turn, err)
		}
	}
}

func TestPeerDiscussionKeepsSeparateAnswers(t *testing.T) {
	for _, tc := range []struct {
		name    string
		asReply bool
		partial bool
	}{
		{"separate conclusion", false, false},
		{"partial delivery", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			api := libraryAPI(t, f)
			a := f.member(t, "甲", domain.Permanent)
			b := f.member(t, "乙", domain.Permanent)
			targets := []domain.ID{b.ID}
			if tc.partial {
				c := f.member(t, "丙", domain.Permanent)
				targets = append(targets, c.ID)
				budgetedDiscussionChannel(t, f, 1)
			}
			ready := budgetedDiscussionProvider(f)
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			source := f.message(t, domain.MessageInput{Content: "听听大家的看法，也告诉我你的结论。", RecipientMemberIDs: []domain.ID{a.ID}}, key("separate"))
			root := takeBudgetedDiscussionRuns(t, ready, f.scope, a)[a.ID]
			sent, err := policyMCP[domain.MessageResult](t, api, root.request.MCPToken, domain.ToolSendMessage, domain.ToolSendMessageInput{
				ToolWrite: domain.ToolWrite{IdempotencyKey: "ask"}, Content: "你觉得呢？", RecipientMemberIDs: targets, AsReply: tc.asReply,
			})
			if err != nil {
				t.Fatal(err)
			}
			checkBudgetedDiscussionAudience(t, sent, b.ID)
			const final = "我还是喜欢「书屿」。"
			root.finish <- final
			peer := takeBudgetedDiscussionRuns(t, ready, f.scope, b)[b.ID]
			peer.finish <- "我也喜欢。"
			run := waitForContextRun(t, f, f.scope, a.ID, source.Message.ID)
			if run.Reply == nil || run.Reply.Content != final {
				t.Fatal("漏掉单独答复")
			}
		})
	}
}

func TestPeerDiscussionRelaysPlainOpinionToOnlyPeer(t *testing.T) {
	f := newFixture(t)
	a := f.member(t, "天然", domain.Permanent)
	b := f.member(t, "科技", domain.Permanent)
	setChatDefault(t, f, a.ID, "lead")
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	source := f.message(t, domain.MessageInput{Content: "你们两个自己讨论一下确定一个比较合适的名字"}, key("topic"))
	first := takeBudgetedDiscussionRuns(t, ready, f.scope, a)[a.ID]
	const opening = "我更喜欢「页间」，比「书屿」好认。你觉得呢？"
	first.finish <- opening
	peer := takeBudgetedDiscussionRuns(t, ready, f.scope, b)[b.ID]
	if !strings.Contains(peer.request.Prompt, opening) || !strings.Contains(peer.request.Prompt, source.Message.Content) {
		t.Fatal("队友没有收到用户原话和发起人的意见")
	}
	const conclusion = "我们选「页间」，名字好认，也适合漫画。"
	peer.finish <- conclusion
	waitFor(t, func() bool {
		run, err := f.s.AgentRun(f.ctx, peer.id.TurnID)
		return err == nil && run.State == domain.RunSucceeded
	})
	history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
	if err != nil || len(history.Items) != 2 || history.Items[0].Content != conclusion || history.Items[0].ReplyToMessageID != source.Message.ID {
		t.Fatalf("未将讨论结论单独发布到原话下 %+v %v", history, err)
	}
	for _, id := range []domain.ID{first.id.TurnID, peer.id.TurnID} {
		run, err := f.s.AgentRun(f.ctx, id)
		if err != nil || run.Trigger != nil && run.Trigger.Content == opening || run.Receipt == nil || run.Receipt.Text == opening {
			t.Fatalf("公开运行记录泄漏了讨论正文 %v", err)
		}
	}
	work, err := f.s.MemberWork(f.ctx, f.scope, b.ID, domain.PageQuery{})
	if err != nil || len(work.Items) != 1 || work.Items[0].Title != "后台讨论" {
		t.Fatalf("成员工作标题不应显示后台发言 %+v %v", work, err)
	}
}

func TestPeerDiscussionLeavesOtherMessagesPublic(t *testing.T) {
	f := newFixture(t)
	a := f.member(t, "天然", domain.Permanent)
	f.member(t, "科技", domain.Permanent)
	setChatDefault(t, f, a.ID, "lead")
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{
		"讨论一下当前项目的技术栈", "你们先不要讨论，等我补充。", "“你们讨论一下技术栈”是我刚才的原话", "你们讨论过哪些问题？",
		"你们讨论的结论是什么？", "你们讨论一下，分别在群里发言", "请公开讨论一下技术栈",
	} {
		source := f.message(t, domain.MessageInput{Content: text}, key(text))
		run := takeBudgetedDiscussionRuns(t, ready, f.scope, a)[a.ID]
		run.finish <- "本轮直接答复"
		got := waitForContextRun(t, f, f.scope, a.ID, source.Message.ID)
		if got.Reply == nil || got.Reply.Content != "本轮直接答复" {
			t.Fatalf("误将请求 %q 转为后台讨论", text)
		}
	}
}
