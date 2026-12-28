package store

import (
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
)

func TestQuickChannelOpensExistingWorkspace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workspace.db")
	requireOK(t, initializeFreshTargetDB(path, SyncFull))
	w, r, err := openWALPools(path, SyncFull)
	requireOK(t, err)
	_, err = w.Exec(`INSERT INTO projects(id,workspace_id,name,node_id,created_at)
 SELECT 'legacy',w.id,'未归属项目',n.id,?1 FROM workspaces w CROSS JOIN execution_nodes n WHERE w.is_default=1 AND n.is_default=1;
 INSERT INTO channels(id,project_id,name,created_at) VALUES('old','legacy','新频道',?1)`, nowUTC())
	requireOK(t, err)
	requireOK(t, r.Close())
	requireOK(t, w.Close())
	for i := range 2 {
		db, err := Open(path)
		requireOK(t, err)
		requireOK(t, inspectTargetSchema(db.readDB))
		if i == 0 {
			requireOK(t, db.Update(t.Context(), func(tx domain.Transaction) error {
				p, err := tx.Project("legacy")
				requireOK(t, err)
				if p.Unassigned {
					t.Fatal("存量项目被误标为空白会话")
				}
				p.ID, p.Unassigned = "managed", true
				requireOK(t, tx.InsertProject(p))
				name, err := tx.QuickChannelName("legacy")
				requireOK(t, err)
				requireOK(t, tx.InsertChannel(domain.Channel{ID: "new", ProjectID: "legacy", ChannelInput: domain.ChannelInput{Name: name}, CreatedAt: p.CreatedAt}))
				return tx.StartChannelNaming("new")
			}))
		}
		requireOK(t, db.View(t.Context(), func(tx domain.Reader) error {
			managed, err := tx.Project("managed")
			requireOK(t, err)
			old, err := tx.ChannelByName("legacy", "新频道")
			requireOK(t, err)
			newChannel, err := tx.ChannelByName("legacy", "新频道 2")
			requireOK(t, err)
			if !managed.Unassigned || old.ID != "old" || old.Name != "新频道" || newChannel.ID != "new" || newChannel.Name != old.Name {
				t.Fatalf("重开后项目或频道不符 %+v %+v %+v", managed, old, newChannel)
			}
			return nil
		}))
		var id string
		requireOK(t, db.readDB.QueryRow(`SELECT channel_id FROM channel_naming WHERE state='waiting'`).Scan(&id))
		if id != "new" {
			t.Fatalf("旧频道被标为待命名 %q", id)
		}
		if check, fk, err := CheckIntegrityAndFK(db.writeDB); err != nil || check != "ok" || fk != 0 {
			t.Fatalf("完整性检查失败 %s %d %v", check, fk, err)
		}
		requireOK(t, db.Close())
	}
}
