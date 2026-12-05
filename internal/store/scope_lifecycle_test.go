package store

import (
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestScopeMetadataPreservesAcceptedR6Rows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r6.db")
	now := time.Now().UTC()
	legacy := legacyExecutionNodeFixture(t, path)
	scope := domain.Scope{ProjectID: "p1", ChannelID: "c1"}
	_, err := legacy.ExecContext(t.Context(), `INSERT INTO projects(id,workspace_id,name,created_at) VALUES(?,?,?,?)`,
		scope.ProjectID, defaultWorkspaceID, "原项目", stamp(now))
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacy.ExecContext(t.Context(), `INSERT INTO channels(id,project_id,name,created_at) VALUES(?,?,?,?)`,
		scope.ChannelID, scope.ProjectID, "原频道", stamp(now))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.ExecContext(t.Context(), `ALTER TABLE projects DROP COLUMN archived_at;
		ALTER TABLE channels DROP COLUMN archived_at;`); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		st, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		err = st.View(t.Context(), func(r domain.Reader) error {
			p, err := r.Project(scope.ProjectID)
			if err != nil {
				return err
			}
			c, err := r.Channel(scope)
			if err != nil {
				return err
			}
			if p.Name != "原项目" || c.Name != "原频道" || p.ArchivedAt != nil || c.ArchivedAt != nil {
				t.Fatalf("project and channel changed during migration: %#v %#v", p, c)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
