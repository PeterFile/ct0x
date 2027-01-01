package store

import "agentworkspace/internal/domain"

const botHandoffSchema = `
CREATE TABLE IF NOT EXISTS bot_contact_rules (
	workspace_id TEXT NOT NULL REFERENCES workspaces(id),
	bot_id TEXT NOT NULL,
	mode TEXT NOT NULL CHECK(mode IN ('allow','ask','deny') AND (bot_id<>'' OR mode<>'ask')),
	version INTEGER NOT NULL CHECK(version>0),
	PRIMARY KEY(workspace_id,bot_id)
) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS bot_handoffs (
	source_chat_id TEXT NOT NULL REFERENCES direct_chats(id),
	source_message_id TEXT PRIMARY KEY,
	sender_id TEXT NOT NULL REFERENCES bots(id),
	recipient_id TEXT NOT NULL REFERENCES bots(id) CHECK(recipient_id<>sender_id),
	recipient_name TEXT NOT NULL,
	content TEXT NOT NULL CHECK(trim(content)<>''),
	grant_key TEXT NOT NULL CHECK(length(grant_key)=64),
	state TEXT NOT NULL CHECK(state IN ('pending','dismissed','sent','unknown','reported')),
	delivery_chat_id TEXT UNIQUE REFERENCES direct_chats(id) CHECK(delivery_chat_id<>source_chat_id),
	turn_id TEXT UNIQUE REFERENCES direct_turns(id),
	report_id TEXT UNIQUE,
	FOREIGN KEY(source_chat_id,source_message_id) REFERENCES direct_messages(chat_id,id),
	FOREIGN KEY(source_chat_id,report_id) REFERENCES direct_messages(chat_id,id),
	CHECK((state IN ('sent','unknown','reported')) = (delivery_chat_id IS NOT NULL)),
	CHECK((delivery_chat_id IS NULL) = (turn_id IS NULL)),
	CHECK((state='reported') = (report_id IS NOT NULL))
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS bot_handoff_by_chat ON bot_handoffs(source_chat_id,state,report_id);
`

func (r repository) BotContactRule(bot domain.ID) (domain.BotContactRule, error) {
	return readOne(r, func(row scanner) (rule domain.BotContactRule, err error) {
		err = row.Scan(&rule.Mode, &rule.Version)
		return
	}, `SELECT COALESCE(c.mode,'allow'),COALESCE(c.version,0) FROM workspaces w
		LEFT JOIN bot_contact_rules c ON c.workspace_id=w.id AND c.bot_id=? WHERE w.id=?`, bot, defaultWorkspaceID)
}

func (r repository) SetBotContactRule(bot domain.ID, next domain.BotContactRule) error {
	return r.change(`INSERT INTO bot_contact_rules(workspace_id,bot_id,mode,version) VALUES(?,?,?,?)
		ON CONFLICT(workspace_id,bot_id) DO UPDATE SET mode=excluded.mode,version=excluded.version
		WHERE bot_contact_rules.version=excluded.version-1`, domain.PreconditionFailed, defaultWorkspaceID, bot, next.Mode, next.Version)
}

func (r repository) HandoffRecipient(name string) (domain.Bot, error) {
	return readOne(r, scanBot, botSelect+` AND name=?`, defaultWorkspaceID, name)
}

func (r repository) HandoffNameExtensions(first string) ([]string, error) {
	return readList(r, func(row scanner) (name string, err error) {
		err = row.Scan(&name)
		return
	}, `SELECT name FROM bots WHERE workspace_id=?1 AND length(name)>length(?2) AND instr(lower(name),lower(?2))=1`, defaultWorkspaceID, first)
}

const handoffSelect = `SELECT source_chat_id,source_message_id,sender_id,recipient_id,recipient_name,content,grant_key,state,
	COALESCE(delivery_chat_id,''),COALESCE(turn_id,''),COALESCE(report_id,'') FROM bot_handoffs`

func scanHandoff(row scanner) (h domain.BotHandoff, err error) {
	err = row.Scan(&h.SourceChatID, &h.ID, &h.SenderID, &h.RecipientID, &h.RecipientName, &h.Content, &h.Grant,
		&h.State, &h.DeliveryChatID, &h.TurnID, &h.ReportID)
	return
}

func (r repository) BotHandoff(chat, id domain.ID) (domain.BotHandoff, error) {
	return readOne(r, scanHandoff, handoffSelect+` WHERE source_chat_id=? AND source_message_id=?`, chat, id)
}

func (r repository) DeliveryHandoff(turn domain.ID) (domain.BotHandoff, error) {
	return readOne(r, scanHandoff, handoffSelect+` WHERE turn_id=?`, turn)
}

func (r repository) PendingHandoffs(chat domain.ID) ([]domain.HandoffPreview, error) {
	return readList(r, func(row scanner) (p domain.HandoffPreview, err error) {
		err = row.Scan(&p.ID, &p.RecipientID, &p.RecipientName, &p.Content)
		return
	}, `SELECT h.source_message_id,h.recipient_id,h.recipient_name,h.content FROM bot_handoffs h
		JOIN direct_messages m ON m.id=h.source_message_id
		WHERE h.source_chat_id=? AND h.state='pending' ORDER BY m.sequence LIMIT 10`, chat)
}

func (r repository) HandoffReports(chat domain.ID, after, before int64) ([]domain.Message, error) {
	return readList(r, scanDirectMessage, directMessageSelect+`
		JOIN bot_handoffs h ON h.source_chat_id=m.chat_id AND h.report_id=m.id
		WHERE h.source_chat_id=? AND h.state='reported' AND m.sequence>? AND m.sequence<?
		AND m.source_kind='member' AND m.sender_id=h.recipient_id ORDER BY m.sequence DESC LIMIT 16`, chat, after, before)
}

func (r repository) InsertBotHandoff(h domain.BotHandoff) error {
	return r.change(`INSERT INTO bot_handoffs(source_chat_id,source_message_id,sender_id,recipient_id,recipient_name,content,grant_key,state)
		SELECT ?1,?2,?3,?4,?5,?6,?7,'pending' WHERE NOT EXISTS(
			SELECT 1 FROM bot_handoffs WHERE source_chat_id=?1 AND recipient_id=?4 AND content=?6
			AND state IN ('pending','sent','unknown')
		)`, domain.Conflict, h.SourceChatID, h.ID, h.SenderID, h.RecipientID, h.RecipientName, h.Content, h.Grant)
}

func (r repository) AdvanceBotHandoff(h domain.BotHandoff, prior domain.HandoffState) error {
	return r.change(`UPDATE bot_handoffs SET state=?,delivery_chat_id=?,turn_id=?,report_id=?
		WHERE source_chat_id=? AND source_message_id=? AND state=?`, domain.Conflict, h.State, nullZero(h.DeliveryChatID),
		nullZero(h.TurnID), nullZero(h.ReportID), h.SourceChatID, h.ID, prior)
}
