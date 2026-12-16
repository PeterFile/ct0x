package platform_test

import (
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/coordination"
	"agentworkspace/internal/domain"
)

func TestPeerDiscussionPublishesOnlyConclusion(t *testing.T) {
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
	source := f.message(t, domain.MessageInput{Content: "你们讨论一下当前项目的技术栈"}, key("topic"))
	post := func(run budgetedDiscussionRun, target domain.Member, body string) domain.MessageResult {
		t.Helper()
		bus := f.s.Events().(*coordination.Events)
		stream := func(text string) {
			bus.PublishLiveActivity(f.scope, run.id.TurnID, run.id.MemberID, domain.ProviderActivity{Phase: domain.LiveResponding, Text: text})
		}
		stream("我去问问")
		for _, frame := range bus.LiveActivityFrames(f.scope, nil) {
			if frame.TurnID == run.id.TurnID && frame.Text != "" {
				t.Errorf("投递前展示了后台发言 %q", frame.Text)
			}
		}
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
		for _, frame := range bus.LiveActivityFrames(f.scope, nil) {
			if frame.TurnID == run.id.TurnID && frame.Text != "" {
				t.Errorf("重复展示了发言 %q", frame.Text)
			}
		}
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
