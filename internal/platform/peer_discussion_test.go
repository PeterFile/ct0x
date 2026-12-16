package platform_test

import (
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestPeerDiscussionPublishesEachContributionOnce(t *testing.T) {
	f := newFixture(t)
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
		sent, err := policyMCP[domain.MessageResult](t, api, run.request.MCPToken, domain.ToolSendMessage, map[string]any{
			"idempotency_key": "contribution", "content": body, "recipient_member_ids": []domain.ID{target.ID},
		})
		if err != nil {
			t.Fatal(err)
		}
		checkBudgetedDiscussionAudience(t, sent, target.ID)
		return sent
	}
	first := takeBudgetedDiscussionRuns(t, ready, f.scope, a)[a.ID]
	opening := post(first, b, "我更喜欢「页间」，比「书屿」好认。你觉得呢？")
	first.finish <- "我已经把自己的看法发给科技了。"
	peer := takeBudgetedDiscussionRuns(t, ready, f.scope, b)[b.ID]
	if !strings.Contains(peer.request.Prompt, opening.Message.Content) {
		t.Fatal("队友没有收到观点")
	}
	response := post(peer, a, "「页间」也适合漫画，就用它吧。")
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
