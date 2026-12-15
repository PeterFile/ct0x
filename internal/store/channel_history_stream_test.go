package store

import (
	"testing"

	"agentworkspace/internal/domain"
)

func TestChannelHistoryFollowsMessageLocationOnly(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for _, id := range []domain.ID{"old", "new"} {
			task := domain.Task{ID: id, ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID, TaskInput: domain.TaskInput{Title: string(id), Kind: domain.GeneralTask}, Revision: 1, Status: domain.TaskOpen, CreatedAt: f.at}
			requireOK(t, tx.SaveTask(task))
		}
		for i, id := range []domain.ID{"old", "", "old", "new", "old", "old"} {
			m := f.message(domain.ID(string(rune('a' + i))))
			m.Content = "旧决定 " + string(m.ID)
			m.SubareaID = id
			m.Background = i == 4
			if i == 1 {
				m.TaskID = "old"
			}
			_, err := tx.InsertMessage(m)
			requireOK(t, err)
		}
		return nil
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		page, err := r.ChannelHistory(f.scope, domain.ToolReadHistoryInput{Query: "旧决定"})
		requireOK(t, err)
		if len(page.Items) != 5 {
			t.Fatalf("wanted all public streams without background, got %d", len(page.Items))
		}
		nearby, err := r.ChannelHistory(f.scope, domain.ToolReadHistoryInput{MessageID: "c", Around: 1})
		requireOK(t, err)
		if len(nearby.Items) != 3 || nearby.Items[0].ID != "a" || nearby.Items[1].SubareaID != "old" || nearby.Items[2].ID != "f" {
			t.Fatal("neighbors followed task links instead of message location")
		}
		return nil
	}))
}

func TestChannelHistoryExecutionLocation(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	s, at := f.scope, f.at
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		return tx.SaveTask(domain.Task{ID: "review", ProjectID: s.ProjectID, ChannelID: s.ChannelID,
			TaskInput: domain.TaskInput{Title: "复查", Kind: domain.GeneralTask}, Revision: 1, Status: domain.TaskOpen, CreatedAt: at})
	}))
	for _, tc := range []struct {
		turn, location, task, want domain.ID
	}{
		{"guest", "review", "", "review"},
		{"main", "", "", ""},
		{"work", "", "review", "review"},
	} {
		t.Run(string(tc.turn), func(t *testing.T) {
			requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
				message := f.message("source-" + tc.turn)
				message.SubareaID = tc.location
				message.TaskID = "review"
				_, err := tx.InsertMessage(message)
				requireOK(t, err)
				requireOK(t, tx.InsertDelivery(domain.Delivery{ID: tc.turn, Scope: s, MessageID: message.ID, RecipientMemberID: "owner", State: domain.DeliveryQueued, CreatedAt: at}))
				requireOK(t, tx.SaveWakeup(domain.Wakeup{ID: tc.turn, Scope: s, TaskID: tc.task, DeliveryID: tc.turn, MemberID: "owner", State: domain.WakeupPending, Reason: "delivery", CreatedAt: at, UpdatedAt: at}))
				requireOK(t, tx.InsertTurn(domain.Turn{ID: tc.turn, Scope: s, TaskID: tc.task, DeliveryID: tc.turn, WakeupID: tc.turn, MemberID: "owner", ClaimToken: "fixture-" + string(tc.turn), State: domain.RunSucceeded, CreatedAt: at, UpdatedAt: at}))
				return tx.InsertExplanation(s, "owner", string(tc.turn), domain.RunExplanation{TurnID: tc.turn, Text: "公开说明 " + string(tc.turn), CreatedAt: at})
			}))
			requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
				hits, err := r.ChannelHistory(s, domain.ToolReadHistoryInput{Query: "公开说明 " + string(tc.turn), Kind: "execution"})
				requireOK(t, err)
				if len(hits.Items) != 1 {
					t.Fatalf("说明命中 %d 条", len(hits.Items))
				}
				page, err := r.ChannelHistory(s, domain.ToolReadHistoryInput{SourceID: hits.Items[0].SourceID, Around: 1})
				requireOK(t, err)
				if len(page.Items) != 2 {
					t.Fatalf("执行和说明返回 %d 条", len(page.Items))
				}
				for _, item := range page.Items {
					if item.TurnID != tc.turn || item.SubareaID != tc.want || item.TaskID != tc.task {
						t.Errorf("执行 %s 归入子区 %q，关联任务 %q", item.ID, item.SubareaID, item.TaskID)
					}
				}
				return nil
			}))
		})
	}
}
