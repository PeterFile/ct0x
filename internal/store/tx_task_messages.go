package store

import "agentworkspace/internal/domain"

func (r repository) LinkTaskMessage(l domain.TaskMessageLink) (domain.TaskMessageLink, error) {
	if err := r.exec(`INSERT INTO task_message_links(project_id,channel_id,task_id,message_id,linked_by,reason,created_at)
		VALUES(?,?,?,?,?,?,?) ON CONFLICT(task_id,message_id) DO NOTHING`,
		l.ProjectID, l.ChannelID, l.TaskID, l.MessageID, l.LinkedBy, l.Reason, stamp(l.CreatedAt)); err != nil {
		return domain.TaskMessageLink{}, err
	}
	return readOne(r, func(row scanner) (domain.TaskMessageLink, error) {
		err := row.Scan(&l.Sequence, &l.LinkedBy, &l.Reason, when(&l.CreatedAt))
		return l, err
	}, `SELECT sequence,linked_by,reason,created_at FROM task_message_links
		WHERE task_id=? AND message_id=? AND project_id=? AND channel_id=?`, l.TaskID, l.MessageID, l.ProjectID, l.ChannelID)
}

func (r repository) TaskMessageTail(s domain.Scope, task domain.ID) (int64, error) {
	return readOne(r, func(row scanner) (sequence int64, err error) {
		err = row.Scan(&sequence)
		return
	}, `SELECT COALESCE(MAX(sequence),0) FROM task_message_links WHERE project_id=? AND channel_id=? AND task_id=?`,
		s.ProjectID, s.ChannelID, task)
}

func (r repository) TaskMessages(s domain.Scope, task domain.ID, after, through int64) ([]domain.TaskMessage, error) {
	return readList(r, func(row scanner) (out domain.TaskMessage, err error) {
		out.Message, err = scanMessageFields(row, []any{&out.Sequence})
		return
	}, `SELECT l.sequence,`+taskMessageColumns+` FROM task_message_links l
		JOIN messages m ON m.id=l.message_id AND m.project_id=l.project_id AND m.channel_id=l.channel_id`+taskQuoteLink+`
		WHERE l.project_id=? AND l.channel_id=? AND l.task_id=?
		AND l.sequence>? AND (?=0 OR l.sequence<=?) ORDER BY l.sequence`, s.ProjectID, s.ChannelID, task, after, through, through)
}
