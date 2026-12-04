package store

import (
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestRouteTopicCandidatesOrderByCreationAndID(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	channel := domain.Scope{ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID}
	recent := f.at.Add(time.Nanosecond)
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for _, topic := range []domain.Thread{
			{ID: "new-a", Scope: channel, TopicKey: "first", Title: "first", Status: domain.ThreadOpen, CreatedAt: recent},
			{ID: "new-z", Scope: channel, TopicKey: "also-first", Title: "second", Status: domain.ThreadOpen, CreatedAt: recent},
			{ID: "timeline", Scope: channel, TopicKey: "channel", Title: "timeline", Status: domain.ThreadOpen, CreatedAt: recent},
		} {
			if err := tx.SaveThread(topic); err != nil {
				return err
			}
		}
		return nil
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		first, err := r.TopicCandidates(channel, domain.PageQuery{Limit: 1})
		requireOK(t, err)
		if len(first.Items) != 1 || first.Items[0].ThreadID != "new-z" || first.NextCursor == "" {
			t.Fatalf("first route candidate page = %+v", first)
		}
		next, err := r.TopicCandidates(channel, domain.PageQuery{Before: first.NextCursor, Limit: 2})
		requireOK(t, err)
		if len(next.Items) != 2 || next.Items[0].ThreadID != "new-a" || next.Items[1].ThreadID != f.scope.ThreadID || next.NextCursor != "" {
			t.Fatalf("next route candidate page = %+v", next)
		}
		public, err := r.Threads(channel, domain.PageQuery{Limit: 1})
		requireOK(t, err)
		if len(public.Items) != 1 || public.Items[0].ID != f.scope.ThreadID {
			t.Fatalf("public list ordering changed = %+v", public)
		}
		return nil
	}))
}
