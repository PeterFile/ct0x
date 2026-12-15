package store

import "agentworkspace/internal/domain"

const attachmentSchema = `
CREATE TABLE IF NOT EXISTS chat_attachments (
	id TEXT PRIMARY KEY NOT NULL,
	project_id TEXT NOT NULL,
	channel_id TEXT NOT NULL,
	name TEXT NOT NULL,
	media_type TEXT NOT NULL,
	size INTEGER NOT NULL CHECK(size>=0),
	blob_hash TEXT NOT NULL,
	author_id TEXT NOT NULL,
	source_message_id TEXT,
	created_at TEXT NOT NULL,
	FOREIGN KEY(channel_id,project_id) REFERENCES channels(id,project_id) ON DELETE CASCADE,
	FOREIGN KEY(source_message_id,project_id,channel_id) REFERENCES messages(id,project_id,channel_id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_chat_attachments_channel ON chat_attachments(channel_id,project_id);
CREATE INDEX IF NOT EXISTS idx_chat_attachments_message ON chat_attachments(source_message_id,project_id,channel_id);`

func (r repository) InsertAttachment(a domain.Attachment) error {
	return r.exec(`INSERT INTO chat_attachments(id,project_id,channel_id,name,media_type,size,blob_hash,author_id,created_at)
		VALUES(?,?,?,?,?,?,?,?,?)`, a.ID, a.ProjectID, a.ChannelID, a.Name, a.MediaType, a.Size, a.BlobHash, a.AuthorID, stamp(a.CreatedAt))
}

func (r repository) BindAttachment(scope domain.Scope, id, message domain.ID) error {
	return r.change(`UPDATE chat_attachments SET source_message_id=?
		WHERE id=? AND project_id=? AND channel_id=? AND author_id=? AND source_message_id IS NULL`,
		domain.NotFound, message, id, scope.ProjectID, scope.ChannelID, domain.LocalUser)
}

func (r repository) Attachment(scope domain.Scope, id domain.ID) (domain.Attachment, error) {
	return readOne(r, func(row scanner) (a domain.Attachment, err error) {
		a.Scope = scope
		err = row.Scan(&a.ID, &a.Name, &a.MediaType, &a.Size, &a.BlobHash, &a.AuthorID, &a.SourceMessageID, when(&a.CreatedAt))
		return
	}, `SELECT id,name,media_type,size,blob_hash,author_id,COALESCE(source_message_id,''),created_at
		FROM chat_attachments WHERE project_id=? AND channel_id=? AND id=?`, scope.ProjectID, scope.ChannelID, id)
}

func (r repository) AttachmentDelivered(scope domain.Scope, message, member domain.ID) (bool, error) {
	return readOne(r, scanBool, `SELECT EXISTS(SELECT 1 FROM deliveries d JOIN wakeups w ON w.delivery_id=d.id
		WHERE d.message_id=? AND d.recipient_member_id=? AND d.project_id=? AND d.channel_id=?
		AND d.state='accepted' AND w.task_id IS NULL)`, message, member, scope.ProjectID, scope.ChannelID)
}
