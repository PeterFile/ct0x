package store

import (
	"errors"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
)

func TestBotOpensExistingWorkspaceWithoutChangingMembers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workspace.db")
	requireOK(t, initializeFreshTargetDB(path, SyncFull))
	w, r, err := openWALPools(path, SyncFull)
	requireOK(t, err)
	at := nowUTC()
	_, err = w.Exec(`INSERT INTO projects(id,workspace_id,name,node_id,created_at)
		SELECT 'p',w.id,'项目',n.id,?1 FROM workspaces w CROSS JOIN execution_nodes n WHERE w.is_default=1 AND n.is_default=1;
		INSERT INTO channels(id,project_id,name,created_at) VALUES('c','p','频道',?1);
		INSERT INTO channel_members(id,project_id,channel_id,name,role,lifecycle,created_at) VALUES('m','p','c','原成员','校对','temporary',?1);
		INSERT INTO messages(sequence,id,project_id,channel_id,sender_id,source_kind,content,created_at)
			VALUES(1,'msg','p','c','m','member','原消息',?1)`, at)
	requireOK(t, err)
	requireOK(t, w.Close())
	requireOK(t, r.Close())
	scope := domain.Scope{ProjectID: "p", ChannelID: "c"}
	for range 2 {
		db, err := Open(path)
		requireOK(t, err)
		requireOK(t, db.View(t.Context(), func(reader domain.Reader) error {
			bots, err := reader.Bots(domain.PageQuery{})
			requireOK(t, err)
			member, err := reader.Member(scope, "m")
			requireOK(t, err)
			message, err := reader.Message(scope, "msg")
			requireOK(t, err)
			if len(bots.Items) != 0 || member.BotID != "" || member.Name != "原成员" || member.Lifecycle != domain.Temporary ||
				member.Avatar != nil || message.SenderID != member.ID || message.Content != "原消息" {
				t.Fatalf("已有数据被修改 %+v %+v %+v", bots, member, message)
			}
			return nil
		}))
		ic, fk, err := CheckIntegrityAndFK(db.writeDB)
		if err != nil || ic != "ok" || fk != 0 {
			t.Fatalf("完整性检查失败 %s %d %v", ic, fk, err)
		}
		requireOK(t, db.Close())
	}
}

func TestBotBindingCannotCrossWorkspaces(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	_, err := f.db.writeDB.Exec(`INSERT INTO workspaces(id,name,is_default) VALUES('external','其他工作区',0)`)
	requireOK(t, err)
	bot := domain.Bot{ID: "foreign", WorkspaceID: "external", Name: "外部", CreatedAt: f.at, UpdatedAt: f.at,
		BotDefaults: domain.BotDefaults{Role: "核对", BotModel: domain.BotModel{ProviderID: "test"}, Avatar: domain.BotAvatar{Shape: "bean", Tint: "blue"}}}
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error { return tx.SaveBot(bot) }))
	err = f.db.Update(f.ctx, func(tx domain.Transaction) error {
		page, err := tx.Bots(domain.PageQuery{})
		requireOK(t, err)
		if _, err := tx.Bot(bot.ID); !errors.Is(err, domain.NotFound) || len(page.Items) != 0 {
			t.Fatalf("暴露其他工作区 Bot %+v %v", page, err)
		}
		member, err := tx.Member(f.scope, "owner")
		requireOK(t, err)
		member.BotID, member.BotOverrides, member.Avatar = bot.ID, &domain.BotOverrides{}, &bot.Avatar
		return tx.SaveMember(member)
	})
	if !errors.Is(err, domain.Conflict) {
		t.Fatalf("允许跨工作区绑定 Bot %v", err)
	}
}
