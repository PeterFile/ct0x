package store

import (
	"errors"
	"path/filepath"
	"strconv"
	"testing"
	"time"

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

func TestPrimaryBotUpgradeAndRemoval(t *testing.T) {
	path := filepath.Join(t.TempDir(), "primary.db")
	requireOK(t, initializeFreshTargetDB(path, SyncFull))
	w, r, err := openWALPools(path, SyncFull)
	requireOK(t, err)
	_, err = w.Exec(botSchema)
	requireOK(t, err)
	_, err = w.Exec(`INSERT INTO workspaces(id,name,is_default) VALUES('other','外部',0);
		INSERT INTO bots(id,workspace_id,name,defaults_json,created_at,updated_at)
			VALUES('foreign','other','外部成员','{}',?1,?1);
		WITH old_bots(id,created) AS (VALUES('z',?1),('a',?1),('0',?2))
		INSERT INTO bots(id,workspace_id,name,defaults_json,created_at,updated_at)
			SELECT b.id,w.id,b.id,'{}',b.created,b.created FROM workspaces w CROSS JOIN old_bots b WHERE w.is_default=1`,
		stamp(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)), stamp(time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)))
	requireOK(t, err)
	requireOK(t, w.Close())
	requireOK(t, r.Close())

	check := func(db *Store, expected domain.ID) {
		t.Helper()
		requireOK(t, db.View(t.Context(), func(reader domain.Reader) error {
			bot, err := reader.PrimaryBot()
			if expected == "" {
				if !errors.Is(err, domain.NotFound) {
					t.Fatalf("空工作区仍有主 Bot %+v %v", bot, err)
				}
				return nil
			}
			requireOK(t, err)
			if bot.ID != expected || !bot.Primary {
				t.Fatalf("主 Bot 应为 %s，得到 %+v", expected, bot)
			}
			page, err := reader.Bots(domain.PageQuery{})
			requireOK(t, err)
			for _, item := range page.Items {
				if item.Primary != (item.ID == expected) || item.WorkspaceID != bot.WorkspaceID {
					t.Fatalf("Bot 列表主身份或范围错误 %+v", item)
				}
			}
			entries, err := reader.BotRoster(expected, "")
			requireOK(t, err)
			if len(entries) != len(page.Items) || entries[0].ID != expected || !entries[0].Self || !entries[0].Primary {
				t.Fatalf("主 Bot 花名册不符 %+v", entries)
			}
			for _, entry := range entries {
				if entry.ID == "foreign" {
					t.Fatal("花名册包含其他工作区的 Bot")
				}
			}
			return nil
		}))
	}
	db, err := Open(path)
	requireOK(t, err)
	check(db, "a")
	requireOK(t, db.Update(t.Context(), func(tx domain.Transaction) error {
		if roster, err := tx.BotRoster("foreign", ""); err != nil || len(roster) > 0 {
			t.Fatalf("外部 Bot 读到了工作区名册 %+v %v", roster, err)
		}
		if err := tx.SetPrimaryBot("foreign"); !errors.Is(err, domain.NotFound) {
			t.Fatalf("允许将外部 Bot 设为主 Bot %v", err)
		}
		return tx.SetPrimaryBot("0")
	}))
	requireOK(t, db.Close())
	db, err = Open(path)
	requireOK(t, err)
	defer db.Close()
	check(db, "0")
	for _, step := range []struct{ remove, next domain.ID }{{"0", "a"}, {"z", "a"}, {"a", ""}} {
		_, err = db.writeDB.Exec("DELETE FROM bots WHERE id=?", step.remove)
		requireOK(t, err)
		check(db, step.next)
	}
}

func TestBotRosterPrioritizesNamedPeers(t *testing.T) {
	f := newFixture(t)
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		workspace, err := tx.Workspace()
		requireOK(t, err)
		for i := range 80 {
			id := "bot-" + strconv.Itoa(i)
			requireOK(t, tx.SaveBot(domain.Bot{ID: domain.ID(id), WorkspaceID: workspace.ID, Name: id, CreatedAt: f.at, UpdatedAt: f.at}))
		}
		entries, err := tx.BotRoster("bot-78", "请找 Bot-79 协助")
		requireOK(t, err)
		if len(entries) != 64 || entries[0].ID != "bot-78" || !entries[0].Self ||
			entries[1].ID != "bot-0" || !entries[1].Primary || entries[2].ID != "bot-79" {
			t.Fatalf("大名册应优先列出本人、主 Bot 和点名对象 %+v", entries)
		}
		return nil
	}))
}
