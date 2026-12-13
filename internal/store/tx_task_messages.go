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

func (r repository) TaskForWorkMessage(s domain.Scope, id domain.ID) (domain.ID, error) {
	ids, err := readList(r, func(row scanner) (id domain.ID, err error) {
		err = row.Scan(&id)
		return
	}, `SELECT a.task_id FROM messages m
		JOIN turns t ON t.reply_message_id=m.id AND t.project_id=m.project_id AND t.channel_id=m.channel_id
		JOIN attempts a ON a.turn_id=t.id AND a.task_id=t.task_id AND a.project_id=t.project_id AND a.channel_id=t.channel_id
		JOIN wakeups q ON q.id=t.wakeup_id AND q.task_id=t.task_id AND q.member_id=t.member_id AND q.assignment_id=a.assignment_id
		JOIN tasks w ON w.id=a.task_id AND w.revision=a.task_revision AND w.assignee_member_id=t.member_id
		JOIN assignments x ON x.id=a.assignment_id AND x.task_id=w.id AND x.worker_member_id=t.member_id AND x.status='completed'
		WHERE m.id=?1 AND m.project_id=?2 AND m.channel_id=?3 AND m.sender_id=t.member_id
		AND m.source_kind='member' AND t.state='succeeded' AND a.state='succeeded' AND NULLIF(t.receipt_json,'')->>'$.text'=m.content
		UNION
		SELECT l.task_id FROM task_message_links l JOIN messages m ON m.id=l.message_id
		WHERE l.message_id=?1 AND l.project_id=?2 AND l.channel_id=?3 AND m.source_kind='local_user_chat'
		AND m.sender_id='user' AND l.linked_by='platform' AND l.reason IN ('task_admission','user_request') LIMIT 2`, id, s.ProjectID, s.ChannelID)
	if err != nil || len(ids) == 0 {
		return "", err
	}
	if len(ids) != 1 {
		return "", domain.PreconditionFailed
	}
	return ids[0], nil
}
