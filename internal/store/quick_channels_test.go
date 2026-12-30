package store

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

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

func TestBotGroupRegistrationAndReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "groups.db")
	db, err := Open(path)
	requireOK(t, err)
	at := time.Now().UTC()
	const remote domain.ExecutionNodeID = "second-host"
	prepare := func(tx domain.Transaction, id domain.ID, node domain.ExecutionNodeID) domain.Scope {
		s := domain.Scope{ProjectID: id, ChannelID: id + "-channel"}
		requireOK(t, tx.InsertProject(domain.Project{
			ID: id, WorkspaceID: defaultWorkspaceID, ProjectInput: domain.ProjectInput{Name: "未归属项目"},
			NodeID: node, Unassigned: true, CreatedAt: at,
		}))
		requireOK(t, tx.InsertChannel(domain.Channel{ID: s.ChannelID, ProjectID: id, ChannelInput: domain.ChannelInput{Name: "工作群"}, CreatedAt: at}))
		for _, bot := range []domain.ID{"a", "b"} {
			avatar := domain.BotAvatar{Shape: "bean", Tint: "blue"}
			requireOK(t, tx.SaveMember(domain.Member{
				ID: id + bot, ProjectID: id, ChannelID: s.ChannelID, Status: domain.MemberActive, CreatorID: domain.LocalUser, OwnerID: domain.LocalUser,
				Avatar: &avatar, JoinKind: domain.ManualJoin, CreatedAt: at,
				MemberInput: domain.MemberInput{BotID: bot, BotOverrides: &domain.BotOverrides{}, Name: string(bot), Role: "复核", Lifecycle: domain.Permanent, ProviderID: "test"},
			}))
		}
		return s
	}
	var local, other domain.Scope
	requireOK(t, db.Update(t.Context(), func(tx domain.Transaction) error {
		node, err := tx.DefaultExecutionNode()
		requireOK(t, err)
		requireOK(t, tx.InsertExecutionNode(remote))
		for _, id := range []domain.ID{"a", "b"} {
			requireOK(t, tx.SaveBot(domain.Bot{
				ID: id, WorkspaceID: defaultWorkspaceID, Name: string(id), CreatedAt: at, UpdatedAt: at,
				BotDefaults: domain.BotDefaults{Role: "复核", BotModel: domain.BotModel{ProviderID: "test"}, Avatar: domain.BotAvatar{Shape: "bean", Tint: "blue"}},
			}))
		}
		local, other = prepare(tx, "local", node), prepare(tx, "other", remote)
		return tx.RegisterBotGroup(local)
	}))
	err = db.Update(t.Context(), func(tx domain.Transaction) error { return tx.RegisterBotGroup(other) })
	if !errors.Is(err, domain.Forbidden) {
		t.Fatalf("在非本机节点上创建了本机 Bot 群聊 %v", err)
	}
	requireOK(t, db.Close())
	db, err = Open(path)
	requireOK(t, err)
	defer db.Close()
	requireOK(t, db.View(t.Context(), func(r domain.Reader) error {
		group, err := r.Channel(local)
		requireOK(t, err)
		plain, err := r.Channel(other)
		requireOK(t, err)
		if !group.BotGroup || plain.BotGroup {
			t.Fatal("重开数据库后丢失群聊标记或把普通频道改成了群聊")
		}
		return nil
	}))
}
