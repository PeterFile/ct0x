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

func TestLegacyChannelAdministratorRequiresAnEligibleMember(t *testing.T) {
	f := newFixture(t)
	for _, tc := range []struct{ allowed, firstState, secondState, want string }{
		{"[]", "active", "active", "A"},
		{`["B"]`, "active", "active", "B"},
		{`["A"]`, "left", "active", ""},
		{`["B"]`, "active", "left", ""},
		{"[]", "left", "active", "B"},
	} {
		row := f.db.writeDB.QueryRow(`WITH channel_labels(id,project_id,name,lookup_name,description,created_at,archived_at,default_chat_member_id)
   AS (VALUES('channel','project','日常','日常','',?,NULL,'A')),
   channel_policies(channel_id,project_id,coordinator_member_id,allowed_worker_ids_json,is_current)
   AS (VALUES('channel','project','B',?,1)),
   channel_members(id,project_id,channel_id,status,task_id)
   AS (VALUES('A','project','channel',?,NULL),('B','project','channel',?,NULL))
   `+channelSelect, stamp(f.at), tc.allowed, tc.firstState, tc.secondState, "project")
		c, err := scanChannel(row)
		if err != nil || string(c.DefaultChatMemberID) != tc.want {
			t.Fatalf("旧频道状态 %+v 返回 %+v %v", tc, c, err)
		}
	}
}
