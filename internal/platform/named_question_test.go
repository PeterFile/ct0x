package platform_test

import (
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestNamedQuestionOnlyWakesAddressee(t *testing.T) {
	f := newFixture(t)
	lead := f.member(t, "天然", domain.Permanent)
	target := f.member(t, "科技", domain.Permanent)
	setChatDefault(t, f, lead.ID, "lead")
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	for i, question := range []string{"科技你觉得这个项目怎么样", "科技，你觉得这个项目要换个名字的话换成什么比较好", "请让科技本人回答一下"} {
		in := domain.MessageInput{Content: question}
		source := f.message(t, in, key(question)).Message
		got := routeMessage(t, f, source.ID, domain.MessageRouteResolved)
		if !slices.Equal(got.Route.RecipientMemberIDs, []domain.ID{target.ID}) {
			t.Fatalf("unexpected route for %q: %v, went to default: %t", question, got.Route, slices.Contains(got.Route.RecipientMemberIDs, lead.ID))
		}
		if replay := f.message(t, in, key(question)); replay.Message.ID != source.ID {
			t.Fatal("retry created another question")
		}
		reply := takeBudgetedDiscussionRuns(t, ready, f.scope, target)[target.ID]
		if !strings.Contains(reply.request.Prompt, question) {
			t.Fatal("original question missing from target's turn")
		}
		reply.finish <- "我选页间。"
		waitFor(t, func() bool {
			history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
			if err != nil || len(history.Items) != 2*(i+1) {
				return false
			}
			return slices.ContainsFunc(history.Items, func(m domain.Message) bool {
				return m.SenderID == target.ID && m.Content == "我选页间。" && m.ReplyToMessageID == source.ID && m.QuoteExcerpt == question
			})
		})
	}
}
