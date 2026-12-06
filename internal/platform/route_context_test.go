package platform_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestMessageRouteHTTPIncludesLongScopedHistoryAndKeepsContextSeparate(t *testing.T) {
	const originalText = "逐项核验每一条记录"
	const localReply = "成员刚核对导出错误"
	const otherTopicClue = "告警话题的采样线索"
	const foreignText = "另一个频道的源内容"
	var anchor domain.Message
	var original domain.ID
	calls := 0
	f, _ := routedFixture(t, testMessageRouter(func(_ context.Context, req routeproposal.Request) (routeproposal.Proposal, error) {
		calls++
		var input struct {
			TextSources   []struct{ Ref, Text string } `json:"text_sources"`
			RecentContext []struct {
				TopicRef string `json:"topic_ref"`
				Author   string
				Text     string
			} `json:"recent_context"`
		}
		if err := json.Unmarshal([]byte(req.Prompt()), &input); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(req.Prompt(), foreignText) || strings.Contains(req.Prompt(), string(original)) {
			t.Fatal("route input exposed a foreign message or persistent source ID")
		}
		var historyRef string
		for _, source := range input.TextSources {
			if strings.Contains(source.Text, originalText) {
				historyRef = source.Ref
			}
			if strings.Contains(source.Text, otherTopicClue) || strings.Contains(source.Text, localReply) {
				t.Errorf("semantic-only context appeared as an authority source: %+v", source)
			}
		}
		if historyRef != "U11" {
			t.Fatalf("the long source behind more than 24 recent messages did not reach the router: ref=%q", historyRef)
		}
		var replySeen, clueSeen bool
		for _, entry := range input.RecentContext {
			replySeen = replySeen || entry.Text == localReply && entry.Author == "member" && entry.TopicRef == "T1"
			clueSeen = clueSeen || entry.Text == otherTopicClue && entry.Author == "local_user" && entry.TopicRef != "" && entry.TopicRef != "T1"
		}
		if !replySeen || !clueSeen {
			t.Fatalf("missing recent or comparison context: local=%t comparison=%t", replySeen, clueSeen)
		}
		output := strings.Replace(discussionRoute, `"acceptance_criterion":null`,
			fmt.Sprintf(`"acceptance_criterion":{"source_ref":%q,"quote":%q}`, historyRef, originalText), 1)
		proposal, err := req.Decode(strings.NewReader(output))
		if err != nil || proposal.Acceptance == nil || proposal.Acceptance.MessageID != original {
			t.Fatalf("model proposal did not bind the same original message: %+v, %v", proposal, err)
		}
		return proposal, nil
	}))

	owner := f.member(t, "导出经办人", domain.Permanent)
	focus := f.fixtureTopic(t, "导出异常", "route-context-focus")
	other := f.fixtureTopic(t, "告警对比", "route-context-comparison")
	foreign, err := f.s.CreateChannel(f.ctx, f.scope.ProjectID, domain.ChannelInput{Name: "其他频道"}, key("route-context-foreign"))
	if err != nil {
		t.Fatal(err)
	}
	f2 := f
	f2.scope.ChannelID = foreign.ID
	f2.publicTopicMessage(t, foreignText, "未授权话题", "route-context-foreign-message")
	err = f.db.Update(f.ctx, func(tx domain.Transaction) error {
		add := func(id domain.ID, scope domain.Scope, author domain.ID, kind domain.SourceKind, text string) domain.Message {
			t.Helper()
			message, err := tx.InsertMessage(domain.Message{
				ID: id, Scope: scope, SenderID: author, SourceKind: kind, Content: text, CreatedAt: time.Now().UTC(),
			})
			if err != nil {
				t.Fatal(err)
			}
			return message
		}
		original = add("stable-private-criterion-id", focus, domain.LocalUser, domain.SourceUser, strings.Repeat("原", 400)+originalText).ID
		for i := 0; i < 10; i++ {
			add(domain.ID(fmt.Sprintf("same-topic-source-%d", i)), focus, domain.LocalUser, domain.SourceUser, fmt.Sprintf("之前讨论细节 %d", i))
		}
		add("other-topic-clue", other, domain.LocalUser, domain.SourceUser, otherTopicClue)
		for i := 0; i < 36; i++ {
			add(domain.ID(fmt.Sprintf("current-topic-reply-%d", i)), focus, owner.ID, domain.SourceMember, fmt.Sprintf("核对步骤 %d", i))
		}
		add("recent-focus-reply", focus, owner.ID, domain.SourceMember, localReply)
		anchor = add("explicit-reply-anchor", focus, owner.ID, domain.SourceMember, "还需要讨论原始报告")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	api := libraryAPI(t, f)
	out := libraryResponse[domain.MessageResult](t, libraryRequest(t, api, http.MethodPost, channelAPI(f.scope)+"/messages",
		"route-context-request", "", domain.MessageInput{Content: "接着核对原始报告", ReplyToMessageID: anchor.ID}), http.StatusCreated)
	if calls != 1 || out.Message.EffectiveThreadID != focus.ThreadID || out.Message.Route == nil ||
		out.Message.Route.Status != domain.MessageRouteResolved || out.Task != nil || out.Decision != nil {
		t.Fatalf("route context changed execution authority or topic scope: calls=%d result=%+v", calls, out)
	}
}

func TestMessageRouteKeepsConcurrentMemberReplyOutOfTheReservedContext(t *testing.T) {
	const priorText = "模型应看到预留之前的成员回复"
	const lateText = "等待模型期间追加的成员回复"
	var f fixture
	var scope domain.Scope
	var author domain.ID
	calls := 0
	insertReply := func(id domain.ID, content string) error {
		return f.db.Update(f.ctx, func(tx domain.Transaction) error {
			_, err := tx.InsertMessage(domain.Message{ID: id, Scope: scope, SenderID: author,
				SourceKind: domain.SourceMember, Content: content, CreatedAt: time.Now().UTC()})
			return err
		})
	}
	f, _ = routedFixture(t, testMessageRouter(func(_ context.Context, req routeproposal.Request) (routeproposal.Proposal, error) {
		calls++
		if !strings.Contains(req.Prompt(), priorText) || strings.Contains(req.Prompt(), lateText) {
			t.Errorf("router received the wrong version of recent history: %s", req.Prompt())
		}
		if err := insertReply("runtime-reply-after-reserve", lateText); err != nil {
			return routeproposal.Proposal{}, err
		}
		return req.Decode(strings.NewReader(discussionRoute))
	}))
	author = f.member(t, "正在协作的成员", domain.Permanent).ID
	scope = f.fixtureTopic(t, "进行中的讨论", "active-route-context")
	if err := insertReply("runtime-reply-before-reserve", priorText); err != nil {
		t.Fatal(err)
	}
	out := f.message(t, domain.MessageInput{ThreadID: scope.ThreadID, RecipientMemberIDs: []domain.ID{author}, Content: "请继续讨论"},
		key("route while member replies"))
	if calls != 1 || out.Message.Route == nil || out.Message.Route.Status != domain.MessageRouteResolved || len(out.Deliveries) != 1 ||
		out.Deliveries[0].RecipientMemberID != author {
		t.Fatalf("concurrent member reply blocked or changed authorized delivery: calls=%d result=%+v", calls, out)
	}
}
