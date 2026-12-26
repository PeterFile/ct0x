package store

import (
	"errors"
	"slices"
	"testing"

	"agentworkspace/internal/domain"
)

func TestDirectQuestionsInboxPaginatesAcrossEqualTimes(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	channel := domain.Decision{ID: "d0", Kind: domain.GeneralDecision, Scope: f.scope, Relay: "origin_channel", Status: domain.DecisionOpen,
		AuthorMemberID: domain.Platform, Version: 1, SourceMessageID: "channel-source", Question: domain.DecisionQuestion{Text: "频道问题"}, CreatedAt: f.at}
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		_, err := tx.InsertMessage(f.message(channel.SourceMessageID))
		requireOK(t, err)
		requireOK(t, tx.SaveDecision(channel))
		w, err := tx.Workspace()
		requireOK(t, err)
		node, err := tx.DefaultExecutionNode()
		requireOK(t, err)
		requireOK(t, tx.SaveBot(domain.Bot{ID: "bot", Name: "助手", WorkspaceID: w.ID, CreatedAt: f.at, UpdatedAt: f.at}))
		for _, id := range []domain.ID{"a", "c", "hidden"} {
			chat := domain.DirectChat{ID: id, DirectChatInput: domain.DirectChatInput{Title: "同名聊天", BotID: "bot", ProjectID: "p"},
				WorkspaceID: w.ID, NodeID: node, OwnerID: domain.LocalUser, CreatedAt: f.at, UpdatedAt: f.at}
			if id == "hidden" {
				chat.OwnerID = "other"
			}
			requireOK(t, tx.InsertDirectChat(chat))
			input, err := tx.InsertDirectMessage(domain.Message{DirectChatID: id, ID: "input-" + id, SenderID: domain.LocalUser, SourceKind: domain.SourceUser, CreatedAt: f.at})
			requireOK(t, err)
			requireOK(t, tx.EnqueueDirectTurn("turn-"+id, input))
			source, err := tx.InsertDirectMessage(domain.Message{DirectChatID: id, ID: "source-" + id, SenderID: "bot", SourceKind: domain.SourceMember, CreatedAt: f.at})
			requireOK(t, err)
			d := domain.Decision{ID: "dq_" + id, DirectChatID: id, AuthorTurnID: "turn-" + id, SourceMessageID: source.ID, CreatedAt: f.at,
				Version: 1, Question: domain.DecisionQuestion{Action: domain.NativeReply, Text: "私聊问题"}}
			if id == "c" {
				wrong := d
				wrong.AuthorTurnID = "turn-a"
				if err := tx.InsertDirectQuestion(wrong); !errors.Is(err, domain.Invalid) {
					t.Fatalf("跨聊天轮次未拒绝 %v", err)
				}
				wrong.AuthorTurnID, wrong.SourceMessageID = d.AuthorTurnID, "input-a"
				if err := tx.InsertDirectQuestion(wrong); !errors.Is(err, domain.Invalid) {
					t.Fatalf("跨聊天原题未拒绝 %v", err)
				}
			}
			requireOK(t, tx.InsertDirectQuestion(d))
		}
		return nil
	}))
	check := func(answered bool) {
		t.Helper()
		requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
			list := r.PendingDecisions
			if answered {
				list = r.DecisionReceipts
			}
			var ids []domain.ID
			for q := (domain.PageQuery{Limit: 1}); ; {
				page, err := list(domain.Scope{}, q)
				requireOK(t, err)
				if len(page.Items) != 1 || len(ids) >= 3 {
					t.Fatalf("混合分页丢失或重复 %v", ids)
				}
				d := page.Items[0]
				if d.ID != channel.ID && (d.ChannelID != "" || d.DirectChatTitle != "同名聊天" || d.AuthorName != "助手" || d.BotID != "bot") {
					t.Fatalf("私聊来源错误 %s", d.ID)
				}
				ids = append(ids, d.ID)
				if page.NextCursor == "" {
					break
				}
				q.Before = page.NextCursor
			}
			if !slices.Equal(ids, []domain.ID{"dq_c", "dq_a", channel.ID}) {
				t.Fatalf("同一时间的排序或可见性错误 %v", ids)
			}
			for _, scope := range []domain.Scope{{ProjectID: "p"}, f.scope} {
				page, err := list(scope, domain.PageQuery{})
				requireOK(t, err)
				if len(page.Items) != 1 || page.Items[0].ID != channel.ID {
					t.Fatal("频道或项目筛选混入私聊")
				}
			}
			return nil
		}))
	}
	check(false)
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		channel.Status, channel.AnswerID, channel.AnswerText, channel.AnswerMessageID, channel.AnsweredAt = domain.DecisionAnswered, "receipt", "已答", "reply", &f.at
		_, err := tx.InsertMessage(f.message(channel.AnswerMessageID))
		requireOK(t, err)
		requireOK(t, tx.SaveDecision(channel))
		for _, id := range []domain.ID{"a", "c"} {
			d, err := tx.DirectDecision("dq_" + id)
			requireOK(t, err)
			answer, err := tx.InsertDirectMessage(domain.Message{DirectChatID: id, ID: "reply-" + id, SenderID: domain.LocalUser, SourceKind: domain.SourceUser, CreatedAt: f.at})
			requireOK(t, err)
			d.AnswerID, d.AnswerMessageID, d.AnswerText, d.AnsweredAt = "answer-"+id, answer.ID, "答复", &f.at
			if id == "c" {
				wrong := d
				wrong.AnswerMessageID = "input-a"
				if err := tx.AnswerDirectQuestion(wrong); !errors.Is(err, domain.Invalid) {
					t.Fatalf("跨聊天答复未拒绝 %v", err)
				}
			}
			requireOK(t, tx.AnswerDirectQuestion(d))
		}
		return nil
	}))
	check(true)
}
