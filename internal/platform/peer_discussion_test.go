package platform_test

import (
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/coordination"
	"agentworkspace/internal/domain"
)

func TestPeerDiscussionPublishesEachContributionOnce(t *testing.T) {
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
	source := f.message(t, domain.MessageInput{Content: "你们两个自己讨论一下确定一个比较合适的名字"}, key("topic"))
	post := func(run budgetedDiscussionRun, target domain.Member, body string) domain.MessageResult {
		t.Helper()
		bus := f.s.Events().(*coordination.Events)
		stream := func(text string) {
			bus.PublishLiveActivity(f.scope, run.id.TurnID, run.id.MemberID, domain.ProviderActivity{Phase: domain.LiveResponding, Text: text})
		}
		stream("我去问问")
		input := map[string]any{
			"idempotency_key": "contribution", "as_reply": true, "content": body, "recipient_member_ids": []domain.ID{target.ID},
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
				t.Fatalf("重复展示了发言 %q", frame.Text)
			}
		}
		if run.request.CWD != root {
			t.Fatal("讨论成员没有使用同一项目目录")
		}
		for _, rule := range []string{"as_reply=true", "end your turn", "sharing the project", "Never sleep", "poll history", "shell commands"} {
			if !strings.Contains(run.request.SystemPrompt, rule) {
				t.Errorf("讨论成员缺少发言后交出本轮的指引 %q", rule)
			}
		}
		if _, err := budgetedDiscussionPost(f, run.id, "repeat", "我已经发给队友了。"); err == nil {
			t.Fatal("本轮已经正式发言，不应再次汇报")
		}
		return sent
	}
	first := takeBudgetedDiscussionRuns(t, ready, f.scope, a)[a.ID]
	opening := post(first, b, "我更喜欢「页间」，比「书屿」好认。你觉得呢？")
	first.finish <- "我已经把自己的看法发给科技了。"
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
	response := post(peer, a, "「页间」也适合漫画，就用它吧。")
	if response.Message.ReplyToMessageID != opening.Message.ID {
		t.Fatal("未接续队友发言")
	}
	peer.finish <- "我已经回了天然。"
	last := takeBudgetedDiscussionRuns(t, ready, f.scope, a)[a.ID]
	const decision = "那就定「页间」。"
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
	want := []string{source.Message.Content, opening.Message.Content, response.Message.Content, decision}
	if !slices.Equal(got, want) {
		t.Fatalf("频道消息 = %q，期望 %q", got, want)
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
