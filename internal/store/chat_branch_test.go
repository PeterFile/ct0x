package store

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestChatBranchOpensExistingDirectHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "before-branches.db")
	requireOK(t, initializeFreshTargetDB(path, SyncFull))
	w, r, err := openWALPools(path, SyncFull)
	requireOK(t, err)
	_, err = w.Exec(botSchema + directChatSchema + directQuestionSchema)
	requireOK(t, err)
	at := time.Date(2026, 12, 1, 1, 2, 3, 0, time.UTC)
	_, err = w.Exec(`INSERT INTO bots(id,workspace_id,name,defaults_json,created_at,updated_at)
		SELECT 'old-bot',id,'原助手','{}',?1,?1 FROM workspaces WHERE is_default=1;
		INSERT INTO direct_chats(id,workspace_id,owner_id,node_id,bot_id,title,session_json,created_at,updated_at)
		SELECT 'old-chat',w.id,'user',n.id,'old-bot','旧私聊','{"ID":"old-session","Generation":3}',?1,?1
		FROM workspaces w CROSS JOIN execution_nodes n WHERE w.is_default=1 AND n.is_default=1;
		INSERT INTO direct_messages(id,chat_id,sender_id,source_kind,content,created_at) VALUES
		('old-1','old-chat','user','local_user_chat','问题',?1),
		('old-2','old-chat','old-bot','member','答复',?1),
		('old-3','old-chat','old-bot','member','迟回',?1)`, stamp(at))
	requireOK(t, err)
	requireOK(t, w.Close())
	requireOK(t, r.Close())

	src := domain.BranchSource{DirectChatID: "old-chat", MessageID: "old-2"}
	db, err := Open(path)
	requireOK(t, err)
	requireOK(t, db.Update(t.Context(), func(tx domain.Transaction) error {
		old, err := tx.DirectChat(src.DirectChatID)
		requireOK(t, err)
		if old.Branch != nil || old.Session.Generation != 3 || old.Unread != 2 {
			t.Fatal("打开旧库改变了私聊")
		}
		anchor, err := tx.DirectMessage(old.ID, src.MessageID)
		requireOK(t, err)
		page, err := tx.BranchMessages(src, 0, anchor.Sequence)
		requireOK(t, err)
		if len(page) != 2 || page[0].Content != "问题" || page[1].Content != "答复" || page[1].InheritedAuthor != "原助手" {
			t.Fatal("未按单条消息的序号和原作者读取")
		}
		c := domain.DirectChat{ID: "new-chat", WorkspaceID: old.WorkspaceID, NodeID: old.NodeID, OwnerID: domain.LocalUser,
			DirectChatInput: domain.DirectChatInput{BotID: old.BotID, Title: "新分支"}, CreatedAt: at.Add(time.Hour), UpdatedAt: at.Add(time.Hour),
			Session: domain.DirectSession{ID: "new-session", Generation: 1}, ParentGeneration: old.Session.Generation,
			Branch: &domain.ChatBranch{Source: src, SourceTitle: old.Title, MessageCount: 2, AnchorMessageID: "new-2"}}
		requireOK(t, tx.InsertDirectChat(c))
		input, err := tx.InsertDirectMessage(domain.Message{ID: "new-1", DirectChatID: c.ID, SenderID: domain.LocalUser, SourceKind: domain.SourceUser,
			Content: "问题", CreatedAt: at, InheritedAuthor: "你"})
		requireOK(t, err)
		_, err = tx.InsertDirectMessage(domain.Message{ID: "new-2", DirectChatID: c.ID, SenderID: old.BotID, SourceKind: domain.SourceMember,
			Content: "答复", ReplyToMessageID: input.ID, CreatedAt: at, InheritedAuthor: "原助手"})
		requireOK(t, err)
		requireOK(t, tx.InsertChatBranch(c))
		if err := tx.EnqueueDirectTurn("replayed", input); !errors.Is(err, domain.Conflict) {
			t.Fatalf("继承消息被执行 %v", err)
		}
		return nil
	}))
	requireOK(t, db.Close())
	db, err = Open(path)
	requireOK(t, err)
	defer db.Close()
	requireOK(t, db.View(t.Context(), func(reader domain.Reader) error {
		chats, err := reader.DirectChats(domain.PageQuery{})
		requireOK(t, err)
		if len(chats.Items) != 2 || chats.Items[0].ID != "new-chat" || chats.Items[1].Unread != 2 {
			t.Fatal("继承历史改变了排序或原聊天的未读")
		}
		c := chats.Items[0]
		if c.Branch == nil || c.Branch.Source != src || c.ParentGeneration != 3 || c.Session.ID != "new-session" ||
			c.ThroughMessageID != "new-2" || c.Unread != 0 || !c.UpdatedAt.Equal(at.Add(time.Hour)) {
			t.Fatal("重开后来源、会话、读位或创建时间有误")
		}
		reply, err := reader.DirectMessage(c.ID, "new-2")
		requireOK(t, err)
		if reply.QuoteExcerpt != "问题" || reply.ReplyToMessageID != "new-1" || reply.InheritedAuthor != "原助手" || !reply.CreatedAt.Equal(at) {
			t.Fatal("重开后继承消息失真")
		}
		queue, err := reader.DirectQueue()
		requireOK(t, err)
		history, err := reader.DirectContext(c.ID, 0, reply.Sequence+1)
		requireOK(t, err)
		if len(queue) != 0 || len(history) != 0 {
			t.Fatal("继承消息混入执行队列或成功轮次")
		}
		return nil
	}))
	if check, fk, err := CheckIntegrityAndFK(db.writeDB); err != nil || check != "ok" || fk != 0 {
		t.Fatalf("重开后完整性检查失败 %s %d %v", check, fk, err)
	}
}
