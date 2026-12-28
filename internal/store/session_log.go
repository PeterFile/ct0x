package store

import (
	"agentworkspace/internal/domain"
	"agentworkspace/internal/usage"
)

const logCandidates = `WITH candidates AS (
	SELECT id,session_id,created_at,state,
		COALESCE(NULLIF(NULLIF(receipt_json,'')->>'native_session_id',''),native_session_id) AS native
	FROM turns WHERE 1=1`

const logGroups = `), ranked AS (
	SELECT *,row_number() OVER (PARTITION BY session_id,native,isolated ORDER BY created_at DESC,id DESC) AS pos
	FROM filtered
), grouped AS (
	SELECT max(id) FILTER (WHERE pos=1) AS latest,max(created_at) AS recent,min(created_at) AS started,
		json_group_array(id ORDER BY pos) AS ids,count(*) FILTER (WHERE state IN ('failed','failed_reconciled','aborted_after_crash','truncated')) AS failures,
		native<>'' AS identified
	FROM ranked GROUP BY session_id,native,isolated
)
SELECT r.project_id,r.channel_id,r.id,COALESCE(r.session_id,''),g.identified,r.member_id,m.name,p.name,c.name,
	COALESCE(r.task_id,''),COALESCE(t.title,''),COALESCE(route.provider_id,s.provider_id,''),
	CASE WHEN msg.background=0 THEN substr(msg.content,1,120) ELSE '' END,
	CASE WHEN msg.background=0 THEN msg.id ELSE '' END,r.reply_message_id,
	g.started,g.recent,r.state,g.failures,g.ids
FROM grouped g JOIN turns r ON r.id=g.latest
JOIN turns first ON first.id=g.ids->>'$[#-1]'
JOIN deliveries d ON d.id=first.delivery_id
JOIN messages msg ON msg.id=d.message_id AND msg.project_id=r.project_id AND msg.channel_id=r.channel_id
LEFT JOIN sessions s ON s.id=r.session_id
LEFT JOIN turn_routes route ON route.turn_id=r.id
JOIN projects p ON p.id=r.project_id
JOIN channel_labels c ON c.id=r.channel_id
JOIN channel_members m ON m.id=r.member_id
LEFT JOIN tasks t ON t.id=r.task_id
WHERE 1=1`

type sessionLogRow struct {
	domain.SessionLog
	ids []domain.ID
}

func (r repository) SessionLogs(q domain.SessionLogQuery) (domain.Page[domain.SessionLog], error) {
	query, args := optionalFilter(logCandidates, "project_id", q.ProjectID, nil)
	query, args = optionalFilter(query, "channel_id", q.ChannelID, args)
	query, args = optionalFilter(query, "member_id", q.MemberID, args)
	query, args = optionalFilter(query, "session_id", q.SessionID, args)
	if q.AnchorRunID == "" {
		query += `), filtered AS (SELECT *,CASE WHEN session_id IS NULL THEN id END AS isolated FROM candidates`
	} else {
		query += `), filtered AS (SELECT x.*,x.id AS isolated FROM candidates x JOIN candidates a
			ON a.id=? AND (x.id=a.id OR (x.session_id=a.session_id AND x.native=a.native))`
		args = append(args, q.AnchorRunID)
	}
	page, err := readPage(r, func(s scanner) (v sessionLogRow, err error) {
		err = s.Scan(&v.ProjectID, &v.ChannelID, &v.ID, &v.SessionID, &v.Native, &v.MemberID, &v.MemberName, &v.ProjectName, &v.ChannelName,
			&v.TaskID, &v.TaskTitle, &v.ProviderID, &v.Preview, &v.MessageID, &v.ReplyMessageID, when(&v.StartedAt), when(&v.CreatedAt),
			&v.State, &v.FailedRounds, jsonInto(&v.ids))
		return
	}, q.PageQuery, func(v sessionLogRow) []string { return timeKey(v.CreatedAt, v.ID) }, query+logGroups, "g.recent, g.latest", args...)
	if err != nil {
		return domain.Page[domain.SessionLog]{}, err
	}
	out := domain.Page[domain.SessionLog]{Items: make([]domain.SessionLog, len(page.Items)), NextCursor: page.NextCursor}
	groups := make([][]domain.ID, len(page.Items))
	for i, row := range page.Items {
		row.Rounds = len(row.ids)
		row.IncompleteUsageRuns = row.Rounds
		row.FirstRunID = row.ids[row.Rounds-1]
		out.Items[i] = row.SessionLog
		groups[i] = row.ids
	}
	if len(groups) == 0 {
		return out, nil
	}
	rows, err := r.tx.QueryContext(r.ctx, `SELECT g.key,r.id,`+runUsageEvidence+`,
		EXISTS(SELECT 1 FROM json_each(r.receipt_json,'$.tools') tool WHERE tool.value->>'state'='failed')
		FROM json_each(?) g CROSS JOIN json_each(g.value) item CROSS JOIN `+usageTurns+`
		WHERE r.id=item.value AND r.receipt_json<>''`, jsonArray(groups))
	if err != nil {
		return out, dbError(err)
	}
	defer rows.Close()
	for rows.Next() {
		var i int
		var u domain.UsageReceipt
		var failed bool
		if err := rows.Scan(&i, &u.RunID, when(&u.Time), &u.Model, jsonInto(&u.Calls), jsonInto(&u.Usage), jsonInto(&u.Accounting), &failed); err != nil {
			return out, dbError(err)
		}
		log := &out.Items[i]
		log.FailedTools = log.FailedTools || failed
		u.ID = u.RunID
		total := usage.SummarizeRun(u, &log.Usage, func(domain.UsageCall) {})
		if total.Calls+total.Aggregates > 0 && total.Calls == len(u.Calls) && (u.Accounting == nil || u.Accounting.Complete) {
			log.IncompleteUsageRuns--
		}
		if log.ID == u.RunID {
			log.Model = publicTraceModel(u.Model)
			if len(u.Calls) > 0 {
				if model := publicTraceModel(u.Calls[len(u.Calls)-1].Model); model != "" {
					log.Model = model
				}
			}
		}
	}
	return out, dbError(rows.Err())
}
