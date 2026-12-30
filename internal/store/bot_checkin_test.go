package store

import (
	"errors"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
)

func TestBotCheckinUpgradeAndReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workspace.db")
	requireOK(t, initializeFreshTargetDB(path, SyncFull))
	w, r, err := openWALPools(path, SyncFull)
	requireOK(t, err)
	_, err = w.Exec(botSchema + primaryBotSchema)
	requireOK(t, err)
	_, err = w.Exec(`INSERT INTO workspaces(id,name,is_default) VALUES('other','其他',0);
		INSERT INTO bots(id,workspace_id,name,defaults_json,created_at,updated_at)
			VALUES ('peer','other','同事','{}',?1,?1),('first',?2,'小满','{}',?1,?1)`, nowUTC(), defaultWorkspaceID)
	requireOK(t, err)
	requireOK(t, w.Close())
	requireOK(t, r.Close())
	key := domain.BotCheckinKey{Kind: "welcome", ID: defaultWorkspaceID, Version: 1}
	foreign := domain.BotCheckinKey{Kind: "welcome", ID: "other", Version: 1}
	for i := range 2 {
		db, err := Open(path)
		requireOK(t, err)
		requireOK(t, db.Update(t.Context(), func(tx domain.Transaction) error {
			visible, err := tx.BotCheckinPending(key)
			requireOK(t, err)
			if visible != (i == 0) {
				t.Fatal("未回填旧工作区问候或重启后重复问候")
			}
			visible, err = tx.BotCheckinPending(foreign)
			requireOK(t, err)
			if visible || !errors.Is(tx.DismissBotCheckin(foreign), domain.PreconditionFailed) {
				t.Fatal("访问了另一工作区的问候")
			}
			if i == 0 {
				return tx.DismissBotCheckin(key)
			}
			return nil
		}))
		requireOK(t, db.Close())
	}
}
