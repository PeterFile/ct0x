package store

import (
	"errors"
	"slices"
	"strconv"
	"time"

	"agentworkspace/internal/domain"
)

const directChatSchema = `
CREATE TABLE IF NOT EXISTS direct_chats (
	id TEXT PRIMARY KEY,
	workspace_id TEXT NOT NULL REFERENCES workspaces(id),
	owner_id TEXT NOT NULL,
	node_id TEXT NOT NULL REFERENCES execution_nodes(id),
	bot_id TEXT NOT NULL REFERENCES bots(id),
	project_id TEXT REFERENCES projects(id) ON DELETE CASCADE,
	title TEXT NOT NULL CHECK(trim(title)<>''),
	read_sequence INTEGER NOT NULL DEFAULT 0 CHECK(read_sequence>=0),
	session_json TEXT NOT NULL CHECK(json_valid(session_json)),
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS direct_chat_order ON direct_chats(workspace_id,owner_id,updated_at,id);
CREATE INDEX IF NOT EXISTS direct_chat_project ON direct_chats(project_id);
CREATE TABLE IF NOT EXISTS direct_messages (
	sequence INTEGER PRIMARY KEY AUTOINCREMENT,
	id TEXT NOT NULL UNIQUE,
	chat_id TEXT NOT NULL REFERENCES direct_chats(id) ON DELETE CASCADE,
	sender_id TEXT NOT NULL,
	source_kind TEXT NOT NULL CHECK(source_kind IN ('local_user_chat','member','platform')),
	content TEXT NOT NULL,
	reply_to TEXT,
	created_at TEXT NOT NULL,
	UNIQUE(chat_id,id),
	UNIQUE(chat_id,sequence),
	FOREIGN KEY(chat_id,reply_to) REFERENCES direct_messages(chat_id,id)
) STRICT;
CREATE INDEX IF NOT EXISTS direct_unread ON direct_messages(chat_id,sequence) WHERE source_kind<>'local_user_chat';
CREATE TABLE IF NOT EXISTS direct_attachments (
	id TEXT PRIMARY KEY,
	chat_id TEXT NOT NULL REFERENCES direct_chats(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	media_type TEXT NOT NULL,
	size INTEGER NOT NULL CHECK(size>=0),
	blob_hash TEXT NOT NULL,
	author_id TEXT NOT NULL,
	source_message_id TEXT,
	created_at TEXT NOT NULL,
	FOREIGN KEY(chat_id,source_message_id) REFERENCES direct_messages(chat_id,id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS direct_files ON direct_attachments(chat_id,source_message_id);
CREATE TABLE IF NOT EXISTS direct_turns (
	id TEXT PRIMARY KEY,
	chat_id TEXT NOT NULL REFERENCES direct_chats(id) ON DELETE CASCADE,
	input_sequence INTEGER NOT NULL UNIQUE,
	state TEXT NOT NULL CHECK(state IN ('queued','starting','running','unknown','not_started','succeeded','failed','aborted')),
	claim_token TEXT NOT NULL DEFAULT '',
	session_id TEXT NOT NULL DEFAULT '',
	generation INTEGER NOT NULL DEFAULT 0,
	route_json TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(route_json)),
	process_json TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(process_json)),
	accepted_at TEXT,
	accepted_native_id TEXT NOT NULL DEFAULT '',
	exited_at TEXT,
	reply_message_id TEXT,
	receipt_json TEXT NOT NULL DEFAULT 'null' CHECK(json_valid(receipt_json)),
	reason TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	FOREIGN KEY(chat_id,input_sequence) REFERENCES direct_messages(chat_id,sequence) ON DELETE CASCADE,
	FOREIGN KEY(chat_id,reply_message_id) REFERENCES direct_messages(chat_id,id)
) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS direct_greetings (
	input_sequence INTEGER PRIMARY KEY REFERENCES direct_turns(input_sequence) ON DELETE CASCADE,
	request_json TEXT NOT NULL CHECK(json_valid(request_json))
) STRICT;
CREATE VIEW IF NOT EXISTS visible_direct_messages AS
	SELECT * FROM direct_messages m WHERE m.source_kind<>'platform'
	OR NOT EXISTS(SELECT 1 FROM direct_greetings g WHERE g.input_sequence=m.sequence);
CREATE TABLE IF NOT EXISTS direct_skill_drafts (
	turn_id TEXT PRIMARY KEY REFERENCES direct_turns(id) ON DELETE CASCADE,
	bot_version TEXT NOT NULL
) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS direct_browser_reads (
 turn_id TEXT PRIMARY KEY REFERENCES direct_turns(id) ON DELETE CASCADE,
 request_json TEXT NOT NULL CHECK(json_valid(request_json)),
 grant_json TEXT CHECK(json_valid(grant_json) OR grant_json IS NULL),
 consumed_at TEXT,
 CHECK(consumed_at IS NULL OR grant_json IS NOT NULL)
) STRICT, WITHOUT ROWID;
CREATE UNIQUE INDEX IF NOT EXISTS direct_busy ON direct_turns(chat_id) WHERE state IN ` + activeRunStates + `;
CREATE INDEX IF NOT EXISTS direct_pending ON direct_turns(state,input_sequence);
CREATE INDEX IF NOT EXISTS direct_turn_order ON direct_turns(chat_id,input_sequence);
CREATE INDEX IF NOT EXISTS direct_chat_pending ON direct_turns(chat_id,input_sequence) WHERE state='queued';
CREATE TABLE IF NOT EXISTS direct_memory_inputs (
	turn_id TEXT PRIMARY KEY REFERENCES direct_turns(id) ON DELETE CASCADE,
	refs_json TEXT NOT NULL CHECK(json_valid(refs_json))
) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS retired_direct_chats (
	chat_id TEXT PRIMARY KEY REFERENCES direct_chats(id),
	project_id TEXT NOT NULL REFERENCES audit_projects(project_id),
	project_name TEXT NOT NULL
) STRICT, WITHOUT ROWID;
CREATE TRIGGER IF NOT EXISTS retain_project_direct_chats BEFORE DELETE ON projects BEGIN
	INSERT INTO retired_direct_chats(chat_id,project_id,project_name)
		SELECT id,OLD.id,OLD.name FROM direct_chats WHERE project_id=OLD.id;
	UPDATE direct_chats SET project_id=NULL,session_json='{}' WHERE project_id=OLD.id;
END;
CREATE TRIGGER IF NOT EXISTS reject_retired_direct_messages BEFORE INSERT ON direct_messages
WHEN EXISTS(SELECT 1 FROM retired_direct_chats WHERE chat_id=NEW.chat_id)
BEGIN SELECT RAISE(ABORT,'已删除项目的私聊只保留历史消息'); END;
CREATE TRIGGER IF NOT EXISTS reject_retired_direct_turns BEFORE INSERT ON direct_turns
WHEN EXISTS(SELECT 1 FROM retired_direct_chats WHERE chat_id=NEW.chat_id)
BEGIN SELECT RAISE(ABORT,'已删除项目的私聊不能继续执行'); END;
CREATE TRIGGER IF NOT EXISTS reject_retired_direct_files BEFORE INSERT ON direct_attachments
WHEN EXISTS(SELECT 1 FROM retired_direct_chats WHERE chat_id=NEW.chat_id)
BEGIN SELECT RAISE(ABORT,'已删除项目的私聊不能上传附件'); END;
` + botHandoffSchema + directBotPartsSchema

const directChatSelect = `SELECT c.id,c.workspace_id,c.owner_id,c.node_id,c.bot_id,b.name,b.defaults_json->'$.avatar',
	COALESCE(c.project_id,''),COALESCE(h.project_name,p.name,''),h.chat_id IS NOT NULL,c.title,c.session_json,c.created_at,c.updated_at,
	COALESCE((SELECT id FROM visible_direct_messages WHERE chat_id=c.id AND sequence=c.read_sequence),''),
	COALESCE((SELECT id FROM visible_direct_messages WHERE chat_id=c.id ORDER BY sequence DESC LIMIT 1),''),
	COALESCE((SELECT id FROM visible_direct_messages WHERE chat_id=c.id AND source_kind<>'local_user_chat'
		AND sequence>c.read_sequence ORDER BY sequence LIMIT 1),''),
	(SELECT count(*) FROM visible_direct_messages WHERE chat_id=c.id AND source_kind<>'local_user_chat' AND sequence>c.read_sequence),
	br.branch_json,COALESCE(br.parent_generation,0),wc.identity,
	EXISTS(SELECT 1 FROM bot_handoffs d WHERE d.delivery_chat_id=c.id)
	FROM direct_chats c LEFT JOIN direct_branches br ON br.chat_id=c.id
	LEFT JOIN direct_branch_checkouts wc ON wc.chat_id=c.id` + directChatVisibility

const directChatVisibility = ` JOIN bots b ON b.id=c.bot_id AND b.workspace_id=c.workspace_id
	JOIN execution_nodes n ON n.id=c.node_id AND n.is_default=1
	LEFT JOIN projects p ON p.id=c.project_id
	LEFT JOIN retired_direct_chats h ON h.chat_id=c.id
	WHERE c.workspace_id=? AND c.owner_id=? AND
	(c.project_id IS NULL OR p.workspace_id=c.workspace_id AND p.node_id=c.node_id AND p.archived_at IS NULL)`

func scanDirectChat(row scanner) (c domain.DirectChat, err error) {
	var identity *string
	err = row.Scan(&c.ID, &c.WorkspaceID, &c.OwnerID, &c.NodeID, &c.BotID, &c.BotName, jsonInto(&c.BotAvatar),
		&c.ProjectID, &c.ProjectName, &c.ReadOnly, &c.Title, jsonInto(&c.Session), when(&c.CreatedAt), when(&c.UpdatedAt),
		&c.ThroughMessageID, &c.LastMessageID, &c.FirstUnreadMessageID, &c.Unread, jsonInto(&c.Branch), &c.ParentGeneration, &identity, &c.Handoff)
	if err == nil && (identity != nil) != (c.Branch != nil && c.Branch.Worktree != nil) {
		return c, domain.PreconditionFailed
	}
	if identity != nil {
		c.WorktreeIdentity = *identity
	}
	if c.Handoff {
		c.FirstUnreadMessageID, c.Unread = "", 0
	}
	return
}

func (r repository) DirectChats(q domain.PageQuery) (domain.Page[domain.DirectChat], error) {
	return readPage(r, scanDirectChat, q, func(c domain.DirectChat) []string { return timeKey(c.UpdatedAt, c.ID) },
		directChatSelect, "c.updated_at, c.id", defaultWorkspaceID, domain.LocalUser)
}

func (r repository) DirectChat(id domain.ID) (domain.DirectChat, error) {
	return readOne(r, scanDirectChat, directChatSelect+` AND c.id=?`, defaultWorkspaceID, domain.LocalUser, id)
}

func (r repository) InsertDirectChat(c domain.DirectChat) error {
	err := r.exec(`INSERT INTO direct_chats(id,workspace_id,owner_id,node_id,bot_id,project_id,title,session_json,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?)`, c.ID, c.WorkspaceID, c.OwnerID, c.NodeID, c.BotID, nullZero(c.ProjectID), c.Title, asJSON(c.Session), stamp(c.CreatedAt), stamp(c.UpdatedAt))
	if err != nil || c.Branch != nil || c.Handoff {
		return err
	}
	return r.exec(`INSERT INTO bot_primary_chats(bot_id,owner_id,chat_id) VALUES(?,?,?)
		ON CONFLICT(bot_id,owner_id) DO NOTHING`, c.BotID, c.OwnerID, c.ID)
}

func (r repository) SaveDirectSession(id domain.ID, prior, next domain.DirectSession) error {
	return r.change(`UPDATE direct_chats SET session_json=? WHERE id=? AND session_json=?
		AND NOT EXISTS(SELECT 1 FROM retired_direct_chats WHERE chat_id=direct_chats.id)`,
		domain.PreconditionFailed, asJSON(next), id, asJSON(prior))
}

func (r repository) MarkDirectRead(id domain.ID, sequence int64) error {
	return r.change(`UPDATE direct_chats SET read_sequence=max(read_sequence,?) WHERE id=?
		AND EXISTS(SELECT 1 FROM visible_direct_messages WHERE chat_id=? AND sequence=?)`, domain.NotFound, sequence, id, id, sequence)
}

const directMessageSelect = `SELECT m.id,m.chat_id,COALESCE(c.project_id,''),m.sequence,m.sender_id,m.source_kind,
    m.source_kind='local_user_chat' AND EXISTS(SELECT 1 FROM bot_relays x WHERE x.chat_id=m.chat_id AND x.id=m.id),
    COALESCE((SELECT x.id FROM bot_relays x WHERE x.chat_id=m.chat_id AND x.proposal_id=m.id AND m.source_kind='platform'),''),
	m.content,m.created_at,COALESCE(q.id,''),COALESCE(substr(q.content,1,240),''),COALESCE(q.source_kind,''),COALESCE(i.author,''),
	EXISTS(SELECT 1 FROM direct_team_plans p WHERE p.reply_id=m.id AND p.chat_id=m.chat_id
		AND NOT EXISTS(SELECT 1 FROM direct_browser_reads b WHERE b.turn_id=p.turn_id)),
	EXISTS(SELECT 1 FROM direct_bot_lookups l WHERE l.chat_id=m.chat_id AND (l.input_id=m.id OR l.reply_id=m.id)),
	m.source_kind='local_user_chat' AND EXISTS(SELECT 1 FROM bot_handoffs req WHERE req.source_message_id=m.id AND req.source_chat_id=m.chat_id),
	EXISTS(SELECT 1 FROM direct_routines p WHERE p.reply_id=m.id AND p.chat_id=m.chat_id
		AND NOT EXISTS(SELECT 1 FROM direct_browser_reads b WHERE b.turn_id=p.turn_id)),
	EXISTS(SELECT 1 FROM direct_routines p WHERE p.notice_id=m.id AND p.chat_id=m.chat_id
		AND NOT EXISTS(SELECT 1 FROM direct_browser_reads b WHERE b.turn_id=p.turn_id))
	FROM visible_direct_messages m JOIN direct_chats c ON m.chat_id=c.id
	LEFT JOIN direct_inherited_messages i ON i.chat_id=m.chat_id AND i.message_id=m.id
	LEFT JOIN visible_direct_messages q ON q.chat_id=m.chat_id AND q.id=m.reply_to`

func scanDirectMessage(row scanner) (m domain.Message, err error) {
	err = row.Scan(&m.ID, &m.DirectChatID, &m.ProjectID, &m.Sequence, &m.SenderID, &m.SourceKind, &m.RelayRequest, &m.RelayID, &m.Content, when(&m.CreatedAt),
		&m.ReplyToMessageID, &m.QuoteExcerpt, &m.QuotedSourceKind, &m.InheritedAuthor,
		&m.HasTeamPlan, &m.HasBotLookup, &m.HandoffRequest, &m.HasRoutine, &m.RoutineNotice)
	return
}

func (r repository) DirectMessage(chat, id domain.ID) (domain.Message, error) {
	return readOne(r, scanDirectMessage, directMessageSelect+` WHERE m.chat_id=? AND m.id=?`, chat, id)
}

func (r repository) InsertDirectMessage(m domain.Message) (domain.Message, error) {
	err := r.tx.QueryRowContext(r.ctx, `INSERT INTO direct_messages(id,chat_id,sender_id,source_kind,content,reply_to,created_at)
		VALUES(?,?,?,?,?,?,?) RETURNING sequence`, m.ID, m.DirectChatID, m.SenderID, m.SourceKind, m.Content, nullZero(m.ReplyToMessageID), stamp(m.CreatedAt)).Scan(&m.Sequence)
	if err != nil {
		return m, dbError(err)
	}
	if m.InheritedAuthor != "" {
		return m, r.exec(`INSERT INTO direct_inherited_messages(chat_id,message_id,author) VALUES(?,?,?)`, m.DirectChatID, m.ID, m.InheritedAuthor)
	}
	return m, r.change(`UPDATE direct_chats SET updated_at=? WHERE id=?`, domain.NotFound, stamp(m.CreatedAt), m.DirectChatID)
}

func (r repository) DirectHistory(chat domain.ID, q domain.HistoryQuery) (domain.Page[domain.Message], error) {
	var page domain.Page[domain.Message]
	query := directMessageSelect + ` WHERE m.chat_id=?`
	args := []any{chat}
	query, args = optionalFilter(query, "m.id", q.MessageID, args)
	if q.Before != "" {
		before, err := strconv.ParseInt(q.Before, 10, 64)
		if err != nil || before <= q.AfterSequence {
			return page, domain.Invalid
		}
		query += ` AND m.sequence<?`
		args = append(args, before)
	}
	if q.AfterSequence > 0 {
		query += ` AND m.sequence>? ORDER BY m.sequence ASC`
		args = append(args, q.AfterSequence)
	} else {
		query += ` ORDER BY m.sequence DESC`
	}
	n := limit(q.Limit)
	items, err := readList(r, scanDirectMessage, query+` LIMIT ?`, append(args, n+1)...)
	if len(items) > n {
		items = items[:n]
		page.NextCursor = strconv.FormatInt(items[n-1].Sequence, 10)
	}
	if err == nil && q.MessageID != "" && len(items) == 0 {
		return page, domain.NotFound
	}
	page.Items = items
	return page, err
}

func (r repository) DirectContext(chat domain.ID, after, before int64) ([]domain.Message, error) {
	items, err := readList(r, scanDirectMessage, directMessageSelect+`
		JOIN direct_turns t ON t.chat_id=m.chat_id AND (m.sequence=t.input_sequence OR m.id=t.reply_message_id)
		WHERE t.chat_id=? AND t.state='succeeded' AND t.input_sequence>? AND t.input_sequence<?
		AND NOT EXISTS(SELECT 1 FROM direct_browser_reads WHERE turn_id=t.id)
		AND NOT EXISTS(SELECT 1 FROM retired_direct_chats WHERE chat_id=t.chat_id)
		ORDER BY t.input_sequence DESC,m.sequence DESC LIMIT 64`, chat, after, before)
	slices.Reverse(items)
	return items, err
}

const directFileSelect = `SELECT a.id,a.chat_id,COALESCE(c.project_id,''),a.name,a.media_type,a.size,a.blob_hash,
	a.author_id,COALESCE(a.source_message_id,''),a.created_at FROM direct_attachments a JOIN direct_chats c ON c.id=a.chat_id
	WHERE a.chat_id=? AND a.author_id=?`

func scanDirectFile(row scanner) (a domain.Attachment, err error) {
	err = row.Scan(&a.ID, &a.DirectChatID, &a.ProjectID, &a.Name, &a.MediaType, &a.Size, &a.BlobHash, &a.AuthorID, &a.SourceMessageID, when(&a.CreatedAt))
	return
}

func (r repository) DirectAttachment(chat, id domain.ID) (domain.Attachment, error) {
	return readOne(r, scanDirectFile, directFileSelect+` AND a.id=?`, chat, domain.LocalUser, id)
}

func (r repository) DirectMessageFiles(chat, message domain.ID) ([]domain.Attachment, error) {
	return readList(r, scanDirectFile, directFileSelect+` AND a.source_message_id=?
		AND NOT EXISTS(SELECT 1 FROM retired_direct_chats WHERE chat_id=a.chat_id) ORDER BY a.created_at,a.id`, chat, domain.LocalUser, message)
}

func (r repository) InsertDirectAttachment(a domain.Attachment) error {
	return r.exec(`INSERT INTO direct_attachments(id,chat_id,name,media_type,size,blob_hash,author_id,created_at)
		VALUES(?,?,?,?,?,?,?,?)`, a.ID, a.DirectChatID, a.Name, a.MediaType, a.Size, a.BlobHash, a.AuthorID, stamp(a.CreatedAt))
}

func (r repository) BindDirectAttachment(chat, id, message domain.ID) error {
	return r.change(`UPDATE direct_attachments SET source_message_id=? WHERE chat_id=? AND id=? AND author_id=? AND source_message_id IS NULL
		AND NOT EXISTS(SELECT 1 FROM retired_direct_chats WHERE chat_id=direct_attachments.chat_id)`,
		domain.NotFound, message, chat, id, domain.LocalUser)
}

func (r repository) EnqueueDirectTurn(id domain.ID, m domain.Message) error {
	return r.exec(`INSERT INTO direct_turns(id,chat_id,input_sequence,state,created_at,updated_at)
		VALUES(?,?,?,'queued',?,?)`, id, m.DirectChatID, m.Sequence, stamp(m.CreatedAt), stamp(m.CreatedAt))
}

func (r repository) DirectQueue() ([]domain.ID, error) {
	return readList(r, func(row scanner) (id domain.ID, err error) { err = row.Scan(&id); return },
		`SELECT t.id FROM direct_turns t WHERE t.state='queued'
		AND NOT EXISTS(SELECT 1 FROM retired_direct_chats WHERE chat_id=t.chat_id)
		AND NOT EXISTS(SELECT 1 FROM direct_turns a WHERE a.chat_id=t.chat_id AND a.state IN `+activeRunStates+`)
		AND NOT EXISTS(SELECT 1 FROM direct_turns a WHERE a.chat_id=t.chat_id AND a.state='queued' AND a.input_sequence<t.input_sequence)
		ORDER BY t.input_sequence LIMIT 100`)
}

func (r repository) RecordDirectGreeting(sequence int64, request domain.DirectGreeting) error {
	return r.exec(`INSERT INTO direct_greetings(input_sequence,request_json) VALUES(?,?)`, sequence, asJSON(request))
}

func (r repository) RecordSkillDraft(turn domain.ID, version time.Time) error {
	return r.exec(`INSERT INTO direct_skill_drafts(turn_id,bot_version) VALUES(?,?)`, turn, stamp(version))
}

const directTurnSelect = `SELECT t.id,t.chat_id,m.id,t.input_sequence,COALESCE(c.project_id,''),t.state,t.claim_token,
	t.session_id,t.generation,t.route_json,t.process_json,t.accepted_at,t.accepted_native_id,t.exited_at,
	COALESCE(t.reply_message_id,''),t.receipt_json,t.reason,t.created_at,t.updated_at,COALESCE(o.origin,''),COALESCE(b.request_json,'null'),d.bot_version,COALESCE(g.request_json,'null')
	FROM direct_turns t JOIN direct_chats c ON c.id=t.chat_id
	JOIN direct_messages m ON m.chat_id=t.chat_id AND m.sequence=t.input_sequence
	LEFT JOIN direct_input_origins o ON o.turn_id=t.id
	LEFT JOIN direct_browser_reads b ON b.turn_id=t.id
	LEFT JOIN direct_skill_drafts d ON d.turn_id=t.id
	LEFT JOIN direct_greetings g ON g.input_sequence=m.sequence`

func scanDirectTurn(row scanner) (t domain.DirectTurn, err error) {
	err = row.Scan(&t.ID, &t.ChatID, &t.MessageID, &t.ContextThrough, &t.ProjectID, &t.State, &t.ClaimToken, &t.SessionID, &t.Generation,
		jsonInto(&t.Route), jsonInto(&t.Process), maybeWhen(&t.AcceptedAt), &t.AcceptedNativeID, maybeWhen(&t.ProcessExitedAt),
		&t.ReplyMessageID, jsonInto(&t.Receipt), &t.Reason, when(&t.CreatedAt), when(&t.UpdatedAt), &t.Origin, jsonInto(&t.BrowserRead), maybeWhen(&t.SkillDraftVersion), jsonInto(&t.Greeting))
	return
}

func (r repository) DirectTurn(id domain.ID) (domain.DirectTurn, error) {
	return readOne(r, scanDirectTurn, directTurnSelect+` WHERE t.id=?`, id)
}

func (r repository) ActiveDirectTurns() ([]domain.DirectTurn, error) {
	return readList(r, scanDirectTurn, directTurnSelect+` WHERE t.state IN `+activeRunStates)
}

func (r repository) CountActiveDirectTurns() (int, error) {
	return readOne(r, func(row scanner) (n int, err error) { err = row.Scan(&n); return },
		`SELECT count(*) FROM direct_turns WHERE state IN `+activeRunStates+` AND exited_at IS NULL`)
}

func (r repository) DirectActivity(chat domain.ID) (domain.DirectActivity, error) {
	v, err := readOne(r, func(row scanner) (a domain.DirectActivity, err error) {
		err = row.Scan(&a.TurnID, &a.State, &a.Reason, &a.MessageID)
		return
	}, `SELECT id,state,reason,COALESCE(reply_message_id,'') FROM direct_turns WHERE id=COALESCE(
		(SELECT id FROM direct_turns WHERE chat_id=?1 AND state IN `+activeRunStates+`),
		(SELECT id FROM direct_turns WHERE chat_id=?1 AND state='queued' ORDER BY input_sequence LIMIT 1),
		(SELECT id FROM direct_turns WHERE chat_id=?1 ORDER BY input_sequence DESC LIMIT 1))`, chat)
	if errors.Is(err, domain.NotFound) {
		return v, nil
	}
	if v.State == domain.RunNotStarted {
		v.State = domain.RunFailed
	}
	return v, err
}

func (r repository) UpdateDirectTurn(t domain.DirectTurn, claim string) error {
	err := r.change(`UPDATE direct_turns SET state=?,claim_token=?,session_id=?,generation=?,route_json=?,process_json=?,
		accepted_at=?,accepted_native_id=?,exited_at=?,reply_message_id=?,receipt_json=?,reason=?,created_at=?,updated_at=?
		WHERE id=? AND chat_id=? AND input_sequence=? AND claim_token=?
		AND (state IN ('starting','running')
			OR state='unknown' AND ?='unknown' AND process_json=? AND exited_at IS NULL AND ? IS NOT NULL
			OR state='queued' AND NOT EXISTS(
			SELECT 1 FROM direct_turns a WHERE a.chat_id=? AND a.input_sequence<? AND a.state='queued'))`,
		domain.PreconditionFailed, t.State, t.ClaimToken, t.SessionID, t.Generation, asJSON(t.Route), asJSON(t.Process), optionalTime(t.AcceptedAt),
		t.AcceptedNativeID, optionalTime(t.ProcessExitedAt), nullZero(t.ReplyMessageID), asJSON(t.Receipt), t.Reason, stamp(t.CreatedAt), stamp(t.UpdatedAt),
		t.ID, t.ChatID, t.ContextThrough, claim, t.State, asJSON(t.Process), optionalTime(t.ProcessExitedAt), t.ChatID, t.ContextThrough)
	if err != nil {
		return err
	}
	if t.State == domain.DirectQueued {
		return nil
	}
	return r.finishBudget(t.Turn)
}

func (r repository) ReconcileDirectTurn(t domain.DirectTurn) error {
	if t.State != domain.RunFailed || t.ProcessExitedAt == nil || t.ReplyMessageID == "" {
		return domain.PreconditionFailed
	}
	if err := r.change(`UPDATE direct_turns SET state='failed',exited_at=?,reply_message_id=?,reason=?,updated_at=?
		WHERE id=? AND chat_id=? AND state='unknown' AND claim_token=? AND process_json=?
		AND session_id=? AND generation=? AND input_sequence=? AND reply_message_id IS NULL`,
		domain.PreconditionFailed, stamp(*t.ProcessExitedAt), t.ReplyMessageID, t.Reason, stamp(t.UpdatedAt),
		t.ID, t.ChatID, t.ClaimToken, asJSON(t.Process), t.SessionID, t.Generation, t.ContextThrough); err != nil {
		return err
	}
	return r.exec(`UPDATE budget_charges SET state='pending' WHERE turn_id=? AND state='reserved'`, t.ID)
}

func (r repository) RecordDirectMemory(turn domain.ID, refs []domain.MemoryReferenceKey) error {
	return r.exec(`INSERT INTO direct_memory_inputs(turn_id,refs_json) VALUES(?,?)`, turn, asJSON(refs))
}

func (r repository) DirectMemoryRecord(chat, reply domain.ID) (domain.DirectMemoryRecord, error) {
	return readOne(r, func(row scanner) (record domain.DirectMemoryRecord, err error) {
		err = row.Scan(&record.ReplyID, jsonInto(&record.References))
		return
	}, `SELECT t.reply_message_id,m.refs_json FROM direct_turns t JOIN direct_memory_inputs m ON m.turn_id=t.id
	WHERE t.id=(SELECT id FROM direct_turns WHERE chat_id=? AND state='succeeded' AND (?='' OR reply_message_id=?)
	ORDER BY input_sequence DESC LIMIT 1)`, chat, reply, reply)
}
