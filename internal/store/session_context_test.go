package store

import (
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestSessionCompactionUsesOneResultInEventOrder(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	finished := f.at.Add(time.Second)
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		insert := func(id domain.ID, kind, payload string, at time.Time) {
			t.Helper()
			requireOK(t, tx.InsertAudit(domain.AuditEvent{ID: id, Scope: f.scope, ActorID: domain.Platform,
				Type: kind, EntityType: "session", EntityID: "session-a", Payload: []byte(payload), CreatedAt: at}))
		}
		insert("request", "session_compaction_requested", `{"request_id":"first","state":"requested"}`, f.at)
		insert("old", "session_compaction_result", `{"request_id":"first","mode":"structured","state":"failed"}`, finished.Add(time.Second))
		insert("final", "session_compaction_result", `{"request_id":"first","mode":"native","state":"completed"}`, finished)
		return nil
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		history, err := r.SessionCompactions(f.scope, "session-a", domain.PageQuery{})
		requireOK(t, err)
		if len(history.Items) != 1 || history.Items[0].Mode != "native" || history.Items[0].State != domain.CompactionCompleted ||
			history.Items[0].FinishedAt == nil || !history.Items[0].FinishedAt.Equal(finished) {
			t.Fatalf("应保留事件顺序最后一条回执的模式、状态和时间，得到 %+v", history.Items)
		}
		return nil
	}))
}
