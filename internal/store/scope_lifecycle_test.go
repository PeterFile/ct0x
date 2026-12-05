package store

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestScopeMetadataPreservesAcceptedR6Rows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r6.db")
	now := time.Now().UTC()
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	scope := domain.Scope{ProjectID: "p1", ChannelID: "c1"}
	err = st.Update(t.Context(), func(tx domain.Transaction) error {
		err := tx.InsertProject(domain.Project{ID: scope.ProjectID, WorkspaceID: defaultWorkspaceID,
			ProjectInput: domain.ProjectInput{Name: "原项目", PolicyTier: domain.ChatOnly}, NodeID: "local", CreatedAt: now})
		if err != nil {
			return err
		}
		return tx.InsertChannel(domain.Channel{ID: scope.ChannelID, ProjectID: scope.ProjectID,
			ChannelInput: domain.ChannelInput{Name: "原频道"}, CreatedAt: now})
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	legacy, err := sql.Open("sqlite", path)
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
		st, err = Open(path)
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
