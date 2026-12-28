package store

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestConversationsUpgradeAndReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "before-conversations.db")
	requireOK(t, initializeFreshTargetDB(path, SyncFull))
	w, r, err := openWALPools(path, SyncFull)
	requireOK(t, err)
	_, err = w.Exec(botSchema + directChatSchema + directQuestionSchema + chatBranchSchema)
	requireOK(t, err)
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	_, err = w.Exec(`INSERT INTO projects(id,workspace_id,name,node_id,created_at)
		SELECT 'p',w.id,'项目',n.id,?1 FROM workspaces w CROSS JOIN execution_nodes n WHERE w.is_default=1 AND n.is_default=1;
		INSERT INTO channels(id,project_id,name,created_at) VALUES('c','p','频道',?1);
		INSERT INTO bots(id,workspace_id,name,defaults_json,created_at,updated_at)
			SELECT 'bot',id,'助手','{}',?1,?1 FROM workspaces WHERE is_default=1;
		WITH chats(id,owner,created) AS (VALUES ('branch','user',?1),('foreign','other',?1),('z','user',?2),('later','user',?3))
		INSERT INTO direct_chats(id,workspace_id,owner_id,node_id,bot_id,title,session_json,created_at,updated_at)
			SELECT c.id,p.workspace_id,c.owner,p.node_id,'bot','会话','{}',c.created,?1 FROM projects p CROSS JOIN chats c;
		INSERT INTO direct_branches VALUES('branch',1,'{}');
		INSERT INTO direct_messages(id,chat_id,sender_id,source_kind,content,created_at) VALUES
			('first','z','user','local_user_chat','旧正文',?2),
			('reply','z','bot','member',?6,?4),
			('other','later','user','local_user_chat','另一条私聊',?5);
		INSERT INTO messages(sequence,id,project_id,channel_id,sender_id,source_kind,content,created_at,background) VALUES
			(1,'user','p','c','user','local_user_chat','发言',?1,0),
			(2,'member','p','c','m','member','最近回复',?3,0),
			(3,'background','p','c','user','local_user_chat','后台',?5,1)`,
		stamp(at), stamp(at.Add(time.Hour)), stamp(at.Add(2*time.Hour)), stamp(at.Add(3*time.Hour)), stamp(at.Add(4*time.Hour)), strings.Repeat("甲", 121))
	requireOK(t, err)
	requireOK(t, w.Close())
	requireOK(t, r.Close())

	for iteration := range 2 {
		db, err := Open(path)
		requireOK(t, err)
		requireOK(t, inspectTargetSchema(db.readDB))
		requireOK(t, db.View(t.Context(), func(reader domain.Reader) error {
			list, err := reader.Conversations()
			requireOK(t, err)
			if len(list.Bots) != 1 || list.Bots[0].PrimaryChatID != "z" || list.Bots[0].LastMessage != strings.Repeat("甲", 120) {
				t.Fatalf("主会话锚点或摘要错误 %+v", list.Bots)
			}
			var ids []domain.ID
			for _, item := range list.Items {
				id := item.DirectChatID
				if item.Channel != nil {
					id = item.Channel.ID
					if item.Channel.Name != "频道" || item.LastMessageAt == nil || !item.LastMessageAt.Equal(at.Add(2*time.Hour)) ||
						item.LastUserMessageAt == nil || !item.LastUserMessageAt.Equal(at) {
						t.Fatalf("频道最近发言时间有误 %+v", item)
					}
				}
				if item.Pinned != (iteration == 1 && (id == "c" || id == "z")) {
					t.Fatalf("置顶错位 %+v", item)
				}
				ids = append(ids, id)
			}
			want := []domain.ID{"later", "z", "c", "branch"}
			if iteration == 1 {
				want = []domain.ID{"later", "z", "c", "a", "branch"}
			}
			if !slices.Equal(ids, want) {
				t.Fatalf("按最近消息排序有误 %v", ids)
			}
			return nil
		}))
		if iteration == 0 {
			requireOK(t, db.Update(t.Context(), func(tx domain.Transaction) error {
				c, err := tx.DirectChat("z")
				requireOK(t, err)
				c.ID = "a"
				requireOK(t, tx.InsertDirectChat(c))
				pinned := true
				for _, pin := range []domain.ConversationPin{{ProjectID: "p", ChannelID: "c", Pinned: &pinned}, {DirectChatID: "z", Pinned: &pinned}} {
					changed, err := tx.SetConversationPin(pin)
					requireOK(t, err)
					if !changed {
						t.Fatal("未保存置顶")
					}
				}
				return nil
			}))
		}
		if check, fk, err := CheckIntegrityAndFK(db.writeDB); err != nil || check != "ok" || fk != 0 {
			t.Fatalf("完整性检查失败 %s %d %v", check, fk, err)
		}
		requireOK(t, db.Close())
	}
}
