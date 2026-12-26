package store

import (
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
)

func TestBotMemoryOpensExistingR25(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workspace.db")
	requireOK(t, initializeFreshTargetDB(path, SyncFull))
	for range 2 {
		db, err := Open(path)
		requireOK(t, err)
		requireOK(t, db.View(t.Context(), func(r domain.Reader) error {
			indexed, err := r.MemoryIndexed("missing")
			if indexed || err != nil {
				t.Fatalf("记忆索引初始化错误 %v %v", indexed, err)
			}
			guards, err := r.MemoryGuards("missing")
			if len(guards) != 0 || err != nil {
				t.Fatalf("记忆历史初始化错误 %+v %v", guards, err)
			}
			return nil
		}))
		requireOK(t, db.Close())
	}
}
