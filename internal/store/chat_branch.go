package store

import "agentworkspace/internal/domain"

const chatBranchSchema = `
CREATE TABLE IF NOT EXISTS direct_branches (
	chat_id TEXT PRIMARY KEY REFERENCES direct_chats(id) ON DELETE CASCADE,
	parent_generation INTEGER NOT NULL CHECK(parent_generation>0),
	branch_json TEXT NOT NULL CHECK(json_valid(branch_json))
) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS direct_branch_checkouts (
	chat_id TEXT PRIMARY KEY REFERENCES direct_branches(chat_id) ON DELETE CASCADE,
	identity TEXT NOT NULL DEFAULT '' CHECK(identity='' OR (length(identity)=64 AND identity NOT GLOB '*[^0-9a-f]*'))
) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS direct_inherited_messages (
	chat_id TEXT NOT NULL,
	message_id TEXT NOT NULL,
	author TEXT NOT NULL CHECK(trim(author)<>''),
	PRIMARY KEY(chat_id,message_id),
	FOREIGN KEY(chat_id,message_id) REFERENCES direct_messages(chat_id,id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
CREATE TRIGGER IF NOT EXISTS reject_inherited_direct_turns BEFORE INSERT ON direct_turns
WHEN EXISTS(SELECT 1 FROM direct_messages m JOIN direct_inherited_messages i ON i.chat_id=m.chat_id AND i.message_id=m.id
	WHERE m.chat_id=NEW.chat_id AND m.sequence=NEW.input_sequence)
BEGIN SELECT RAISE(ABORT,'继承的历史消息不能执行'); END;
`

func (r repository) BranchMessages(src domain.BranchSource, after, through int64) ([]domain.BranchMessage, error) {
	scan := func(row scanner) (m domain.BranchMessage, err error) {
		err = row.Scan(&m.ID, &m.Sequence, &m.SenderID, &m.SourceKind, &m.Content, &m.ReplyToMessageID,
			when(&m.CreatedAt), &m.InheritedAuthor, &m.TaskID, &m.SubareaID, jsonInto(&m.AttachmentNames))
		return
	}
	if src.DirectChatID != "" {
		return readList(r, scan, `SELECT m.id,m.sequence,m.sender_id,m.source_kind,m.content,COALESCE(m.reply_to,''),
			m.created_at,COALESCE(i.author,author.name,''),'','',
			(SELECT json_group_array(a.name) FROM direct_attachments a WHERE a.chat_id=m.chat_id AND a.source_message_id=m.id)
			FROM visible_direct_messages m JOIN direct_chats c ON m.chat_id=c.id
			LEFT JOIN bots author ON m.source_kind='member' AND author.id=m.sender_id AND author.workspace_id=c.workspace_id
			LEFT JOIN direct_inherited_messages i ON i.chat_id=m.chat_id AND i.message_id=m.id`+directChatVisibility+`
			AND h.chat_id IS NULL AND m.chat_id=? AND m.sequence>? AND m.sequence<=?
			ORDER BY m.sequence LIMIT 64`, defaultWorkspaceID, domain.LocalUser, src.DirectChatID, after, through)
	}
	return readList(r, scan, `SELECT m.id,m.sequence,m.sender_id,m.source_kind,m.content,COALESCE(m.reply_to_message_id,''),
		m.created_at,COALESCE(u.name,''),COALESCE(m.task_id,''),COALESCE(m.subarea_id,''),
		(SELECT json_group_array(a.name) FROM chat_attachments a WHERE a.project_id=m.project_id AND a.channel_id=m.channel_id AND a.source_message_id=m.id)
		FROM messages m LEFT JOIN channel_members u ON m.source_kind='member' AND u.project_id=m.project_id AND u.channel_id=m.channel_id AND u.id=m.sender_id
		WHERE m.project_id=? AND m.channel_id=? AND m.subarea_id IS ? AND m.background=0 AND m.sequence>? AND m.sequence<=?
		ORDER BY m.sequence LIMIT 64`, src.ProjectID, src.ChannelID, nullZero(src.SubareaID), after, through)
}

func (r repository) InsertChatBranch(c domain.DirectChat) error {
	if err := r.exec(`INSERT INTO direct_branches(chat_id,parent_generation,branch_json) VALUES(?,?,?)`,
		c.ID, c.ParentGeneration, asJSON(c.Branch)); err != nil {
		return err
	}
	if c.Branch.Worktree != nil {
		if err := r.exec(`INSERT INTO direct_branch_checkouts(chat_id) VALUES(?)`, c.ID); err != nil {
			return err
		}
	}
	return r.change(`UPDATE direct_chats SET read_sequence=(SELECT sequence FROM direct_messages WHERE chat_id=?1 AND id=?2)
		WHERE id=?1 AND EXISTS(SELECT 1 FROM direct_inherited_messages WHERE chat_id=?1 AND message_id=?2)`,
		domain.NotFound, c.ID, c.Branch.AnchorMessageID)
}

func (r repository) BindBranchCheckout(t domain.DirectTurn, identity string) error {
	if identity == "" || t.ClaimToken == "" {
		return domain.PreconditionFailed
	}
	return r.change(`UPDATE direct_branch_checkouts SET identity=? WHERE chat_id=? AND identity=''
		AND EXISTS(SELECT 1 FROM direct_turns WHERE id=? AND chat_id=? AND state='starting' AND claim_token=?)
		AND NOT EXISTS(SELECT 1 FROM retired_direct_chats WHERE chat_id=direct_branch_checkouts.chat_id)`,
		domain.PreconditionFailed, identity, t.ChatID, t.ID, t.ChatID, t.ClaimToken)
}
