package store

import (
	"testing"

	"agentworkspace/internal/domain"
)

func TestScopeMetadataPersistsAcrossReopen(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	s := f.scope
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		p, err := tx.Project(s.ProjectID)
		requireOK(t, err)
		c, err := tx.Channel(s)
		requireOK(t, err)
		p.ArchivedAt, c.ArchivedAt = &f.at, &f.at
		c.DefaultChatMemberID = "owner"
		requireOK(t, tx.SaveProjectMetadata(p))
		return tx.SaveChannelMetadata(c)
	}))
	var path string
	requireOK(t, f.db.writeDB.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&path))
	requireOK(t, f.db.Close())
	reopened, err := Open(path)
	requireOK(t, err)
	t.Cleanup(func() { requireOK(t, reopened.Close()) })
	requireOK(t, reopened.View(f.ctx, func(r domain.Reader) error {
		p, err := r.Project(s.ProjectID)
		requireOK(t, err)
		c, err := r.Channel(s)
		requireOK(t, err)
		if p.ArchivedAt == nil || c.ArchivedAt == nil || c.DefaultChatMemberID != "owner" {
			t.Fatalf("reopened metadata = %+v, %+v", p, c)
		}
		return nil
	}))
}
