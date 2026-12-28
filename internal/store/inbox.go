package store

import (
	"strconv"

	"agentworkspace/internal/domain"
)

const inboxSchema = `CREATE TABLE IF NOT EXISTS inbox_reads (
	user_id TEXT NOT NULL,
	project_id TEXT NOT NULL,
	channel_id TEXT NOT NULL,
	subarea_id TEXT NOT NULL,
	through_sequence INTEGER NOT NULL CHECK(through_sequence > 0),
	PRIMARY KEY(user_id, project_id, channel_id, subarea_id),
	FOREIGN KEY(channel_id, project_id) REFERENCES channels(id, project_id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_inbox_receipts ON decisions(answered_at,id) WHERE recipient_id='user' AND status='answered';
CREATE INDEX IF NOT EXISTS idx_inbox_authorization_origin ON mandates(origin_message_id) WHERE authority_generation=1;
CREATE INDEX IF NOT EXISTS idx_inbox_authorized_wakeup ON wakeups(assignment_id) WHERE reason='authorized_work'`

const inboxFrom = ` FROM channel_labels c JOIN projects p ON p.id=c.project_id
	JOIN messages m ON m.project_id=c.project_id AND m.channel_id=c.id
	LEFT JOIN inbox_reads r ON r.project_id=c.project_id AND r.channel_id=c.id AND r.user_id=?1 AND r.subarea_id=COALESCE(m.subarea_id,'')`

const inboxVisible = `p.archived_at IS NULL AND c.archived_at IS NULL AND m.background=0 AND m.sender_id<>?1 AND
	(m.source_kind='member' OR (m.source_kind='platform' AND EXISTS(
		SELECT 1 FROM decisions d WHERE d.source_message_id=m.id AND d.recipient_id=?1
			AND d.project_id=m.project_id AND d.channel_id=m.channel_id)))`
const inboxUnread = inboxVisible + ` AND m.sequence>COALESCE(r.through_sequence,0)`
const inboxMention = `EXISTS(SELECT 1 FROM json_each(m.recipient_member_ids_json) WHERE value=?1)`

func (r repository) Inbox(user domain.ID) ([]domain.InboxChannel, error) {
	return readList(r, func(row scanner) (c domain.InboxChannel, err error) {
		err = row.Scan(&c.ProjectID, &c.ChannelID, &c.ProjectName, &c.ChannelName, &c.Unread, &c.Mentions, &c.ThroughMessageID, &c.SubareaID, &c.SubareaName)
		return
	}, `WITH unread AS (
		SELECT c.project_id,c.id,p.name AS project_name,c.name AS channel_name,
			count(*) AS total,sum(`+inboxMention+`) AS mentions,max(m.sequence) AS last_seq`+inboxFrom+`
		WHERE `+inboxUnread+` GROUP BY c.project_id,c.id,m.subarea_id)
		SELECT u.project_id,u.id,u.project_name,u.channel_name,u.total,u.mentions,m.id,COALESCE(m.subarea_id,''),COALESCE(t.title,'')
		FROM unread u JOIN messages m ON m.sequence=u.last_seq LEFT JOIN tasks t ON t.id=m.subarea_id ORDER BY u.last_seq DESC`, user)
}

func (r repository) InboxMessages(user domain.ID, scope domain.Scope, subarea domain.ID, mentions bool, q domain.PageQuery) (domain.Page[domain.InboxMessage], error) {
	query := `SELECT COALESCE(cm.name,''),` + messageColumns + inboxFrom + `
		LEFT JOIN channel_members cm ON cm.id=m.sender_id AND cm.channel_id=c.id AND cm.project_id=c.project_id
		WHERE c.project_id=?2 AND c.id=?3 AND m.subarea_id IS ?4 AND ` + inboxUnread
	if mentions {
		query += " AND " + inboxMention
	}
	return readPage(r, func(row scanner) (item domain.InboxMessage, err error) {
		item.Message, err = scanMessageFields(row, []any{&item.SenderName})
		return
	}, q, func(item domain.InboxMessage) []string {
		return []string{strconv.FormatInt(item.Sequence, 10)}
	}, query, "m.sequence", user, scope.ProjectID, scope.ChannelID, nullZero(subarea))
}

func (r repository) MarkInboxRead(user domain.ID, boundary domain.InboxBoundary) error {
	return r.change(`INSERT INTO inbox_reads(user_id,project_id,channel_id,subarea_id,through_sequence)
		SELECT ?1,c.project_id,c.id,?5,m.sequence`+inboxFrom+`
		WHERE c.project_id=?2 AND c.id=?3 AND m.id=?4 AND COALESCE(m.subarea_id,'')=?5 AND `+inboxVisible+`
		ON CONFLICT(user_id,project_id,channel_id,subarea_id) DO UPDATE SET through_sequence=max(through_sequence,excluded.through_sequence)`,
		domain.PreconditionFailed, user, boundary.ProjectID, boundary.ChannelID, boundary.ThroughMessageID, boundary.SubareaID)
}
