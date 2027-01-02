package store

import "agentworkspace/internal/domain"

const botWorkSelect = `WITH work(id,created_at,state,title,project_name,task_title,chat_id,project_id,channel_id,subarea_id,message_id) AS (
	SELECT t.id,t.created_at,t.state,c.title,COALESCE(p.name,''),'',c.id,'','','',
		CASE WHEN t.state='succeeded' OR m.id IS NULL THEN COALESCE(t.reply_message_id,m.id) ELSE m.id END
	FROM direct_turns t JOIN direct_chats c ON c.id=t.chat_id
	LEFT JOIN visible_direct_messages m ON m.chat_id=c.id AND m.sequence=t.input_sequence` + directChatVisibility + `
	AND c.bot_id=? AND h.chat_id IS NULL
	AND (m.id IS NOT NULL OR t.reply_message_id IS NOT NULL)
	UNION ALL
	SELECT COALESCE(t.id,w.id),COALESCE(t.created_at,w.created_at),COALESCE(t.state,'queued'),c.name,p.name,COALESCE(k.title,''),
		'',p.id,c.id,COALESCE(CASE WHEN reply.id IS NULL THEN m.subarea_id ELSE reply.subarea_id END,''),COALESCE(reply.id,m.id)
	FROM bot_members b JOIN channel_members a ON a.id=b.member_id
	JOIN projects p ON p.id=a.project_id AND p.archived_at IS NULL
	JOIN channel_labels c ON c.id=a.channel_id AND c.project_id=p.id AND c.archived_at IS NULL
	JOIN wakeups w ON w.project_id=p.id AND w.channel_id=c.id AND w.member_id=a.id
	JOIN deliveries d ON d.id=w.delivery_id AND d.recipient_member_id=a.id
	JOIN messages m ON m.id=d.message_id AND m.channel_id=c.id AND m.project_id=p.id
	LEFT JOIN turns t ON t.wakeup_id=w.id AND t.member_id=a.id AND t.delivery_id=d.id
	LEFT JOIN messages reply ON reply.id=t.reply_message_id AND t.state='succeeded' AND reply.sender_id=a.id
		AND reply.channel_id=c.id AND reply.project_id=p.id AND reply.background=0 AND reply.source_kind='member'
		AND reply.task_id IS t.task_id AND reply.subarea_id IS CASE
			WHEN t.task_id IS NULL OR w.reason GLOB 'delegate_reply:?*' OR w.reason GLOB 'discussion_invitation:?*' THEN m.subarea_id
			ELSE t.task_id END
	LEFT JOIN tasks k ON k.id=w.task_id AND k.project_id=p.id AND k.channel_id=c.id
	WHERE b.bot_id=? AND p.workspace_id=? AND (t.id IS NOT NULL OR w.state='pending')
		AND (m.background=0 OR reply.id IS NOT NULL)
) SELECT * FROM work WHERE 1=1`

func (r repository) BotWorkLog(id domain.ID, q domain.BotWorkQuery) (domain.Page[domain.BotWorkEntry], error) {
	query := botWorkSelect
	args := []any{defaultWorkspaceID, domain.LocalUser, id, id, defaultWorkspaceID}
	if !q.Day.IsZero() {
		query += " AND created_at>=? AND created_at<?"
		args = append(args, stamp(q.Day), stamp(q.Day.AddDate(0, 0, 1)))
	}
	return readPage(r, func(row scanner) (e domain.BotWorkEntry, err error) {
		err = row.Scan(&e.ID, when(&e.CreatedAt), &e.State, &e.Title, &e.ProjectName, &e.TaskTitle,
			&e.Source.DirectChatID, &e.Source.ProjectID, &e.Source.ChannelID, &e.Source.SubareaID, &e.Source.MessageID)
		return
	}, q.PageQuery, func(e domain.BotWorkEntry) []string {
		return timeKey(e.CreatedAt, e.ID)
	}, query, "created_at, id", args...)
}
