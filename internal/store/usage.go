package store

import "agentworkspace/internal/domain"

const usageSources = `
	JOIN projects p ON p.id = s.project_id
	JOIN channels c ON c.id = s.channel_id AND c.project_id = s.project_id
	JOIN channel_members m ON m.id = s.member_id AND m.project_id = s.project_id AND m.channel_id = s.channel_id
	LEFT JOIN tasks t ON t.id = s.task_id AND t.project_id = s.project_id AND t.channel_id = s.channel_id`

const usageFields = `SELECT s.project_id,p.name,s.channel_id,c.name,COALESCE(s.task_id,''),COALESCE(t.title,''),
	s.member_id,m.name,s.id,`

const runUsageEvidence = `COALESCE(r.receipt_json->>'$.finished_at', r.updated_at),
	COALESCE(r.receipt_json->>'$.provider.pi_model.model',r.receipt_json->>'$.context_window.model',''),
	r.receipt_json->'$.usage_calls',r.receipt_json->'$.usage',r.receipt_json->'$.accounting'`

const turnUsage = usageFields + `s.provider_id,r.id,r.id,d.message_id,r.reply_message_id,` + runUsageEvidence + `
	FROM turns r
	JOIN sessions s ON s.id=r.session_id AND s.project_id=r.project_id AND s.channel_id=r.channel_id AND s.member_id=r.member_id
	JOIN deliveries d ON d.id=r.delivery_id AND d.project_id=r.project_id AND d.channel_id=r.channel_id AND d.recipient_member_id=r.member_id` +
	usageSources + ` WHERE r.receipt_json<>''`

const compactionUsage = usageFields + `COALESCE(a.payload_json->>'$.provider_id',s.provider_id),a.id,'','','',a.created_at,
	COALESCE(a.payload_json->>'$.model',''),NULL,NULL,a.payload_json->'$.accounting'
	FROM audit_events a
	JOIN sessions s ON s.id=a.entity_id AND s.project_id=a.project_id AND s.channel_id=a.channel_id` +
	usageSources + ` WHERE a.actor_id=? AND a.entity_type='session'
	AND a.event_type IN ('session_compaction_result','native_compaction_failed')
	AND a.payload_json->>'$.accounting' IS NOT NULL`

func (r repository) UsageReceipts(q domain.UsageQuery, visit func(domain.UsageReceipt)) error {
	read := func(query string, args ...any) error {
		query, args = optionalFilter(query, "s.project_id", q.ProjectID, args)
		query, args = optionalFilter(query, "s.channel_id", q.ChannelID, args)
		query, args = optionalFilter(query, "s.task_id", q.TaskID, args)
		query, args = optionalFilter(query, "s.member_id", q.MemberID, args)
		query, args = optionalFilter(query, "s.id", q.SessionID, args)
		rows, err := r.tx.QueryContext(r.ctx, query, args...)
		if err != nil {
			return dbError(err)
		}
		defer rows.Close()
		for rows.Next() {
			var u domain.UsageReceipt
			if err := rows.Scan(&u.ProjectID, &u.ProjectName, &u.ChannelID, &u.ChannelName, &u.TaskID, &u.TaskTitle,
				&u.MemberID, &u.MemberName, &u.SessionID, &u.ProviderID, &u.ID, &u.RunID, &u.MessageID, &u.ReplyMessageID,
				when(&u.Time), &u.Model, jsonInto(&u.Calls), jsonInto(&u.Usage), jsonInto(&u.Accounting)); err != nil {
				return dbError(err)
			}
			visit(u)
		}
		return dbError(rows.Err())
	}
	if q.RunID != "" {
		return read(turnUsage+" AND r.id=?", q.RunID)
	}
	if err := read(turnUsage); err != nil {
		return err
	}
	return read(compactionUsage, domain.Platform)
}
