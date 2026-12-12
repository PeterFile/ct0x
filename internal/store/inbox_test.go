package store

import (
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
)

func TestInboxOpensExistingTargetWithoutReadState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workspace.db")
	if err := initializeFreshTargetDB(path, SyncFull); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.View(t.Context(), func(r domain.Reader) error {
		rows, err := r.Inbox(domain.LocalUser)
		if len(rows) != 0 {
			t.Fatalf("已有工作区意外产生未读 %+v", rows)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
