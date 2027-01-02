package store

import (
	"strings"
	"unicode"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/usage"
)

const usageSources = `
	JOIN projects p ON p.id = s.project_id
	JOIN channel_labels c ON c.id = s.channel_id AND c.project_id = s.project_id
	JOIN channel_members m ON m.id = s.member_id AND m.project_id = s.project_id AND m.channel_id = s.channel_id
	LEFT JOIN tasks t ON t.id = s.task_id AND t.project_id = s.project_id AND t.channel_id = s.channel_id`

const usageFields = `SELECT s.project_id,p.name,s.channel_id,c.name,COALESCE(s.task_id,''),COALESCE(t.title,''),
	s.member_id,m.name,s.id,'','',`

const usageTurns = `turns r LEFT JOIN turn_routes route ON route.turn_id=r.id`

const runUsageEvidence = `COALESCE(r.receipt_json->>'$.finished_at', r.updated_at),
	COALESCE(NULLIF(r.receipt_json->>'$.provider.connection.resolved_model.model',''),NULLIF(r.receipt_json->>'$.context_window.model',''),route.model,''),
	r.receipt_json->'$.usage_calls',r.receipt_json->'$.usage',r.receipt_json->'$.accounting'`

const turnUsage = usageFields + `COALESCE(route.provider_id,s.provider_id),route.account_id,COALESCE(pa.label,''),
	r.id,r.id,d.message_id,r.reply_message_id,` + runUsageEvidence + `
	FROM ` + usageTurns + `
	LEFT JOIN provider_accounts pa ON pa.id=route.account_id AND pa.provider_id=route.provider_id
	JOIN sessions s ON s.id=r.session_id AND s.project_id=r.project_id AND s.channel_id=r.channel_id AND s.member_id=r.member_id
	JOIN deliveries d ON d.id=r.delivery_id AND d.project_id=r.project_id AND d.channel_id=r.channel_id AND d.recipient_member_id=r.member_id` +
	usageSources + ` WHERE r.receipt_json<>''`

const compactionUsage = usageFields + `COALESCE(a.payload_json->>'$.provider_id',s.provider_id),
	CASE WHEN s.binding_json->>'$.provider_id' <> '' THEN COALESCE(s.binding_json->>'$.account_id','') END,
	COALESCE(pa.label,''),a.id,'','','',a.created_at,
	COALESCE(a.payload_json->>'$.model',s.binding_json->>'$.model',''),NULL,NULL,a.payload_json->'$.accounting'
	FROM audit_events a
	JOIN sessions s ON s.id=a.entity_id AND s.project_id=a.project_id AND s.channel_id=a.channel_id
	LEFT JOIN provider_accounts pa ON pa.id=s.binding_json->>'$.account_id' AND pa.provider_id=s.provider_id` +
	usageSources + ` WHERE a.actor_id=? AND a.entity_type='session'
	AND a.event_type IN ('session_compaction_result','native_compaction_failed')
	AND a.payload_json->>'$.accounting' IS NOT NULL`

const directUsage = `SELECT COALESCE(s.project_id,h.project_id,''),COALESCE(p.name,h.project_name,''),'',s.title,'','','',b.name,r.session_id,
	s.id,b.id,route.provider_id,route.account_id,COALESCE(pa.label,''),r.id,r.id,COALESCE(m.id,''),COALESCE(r.reply_message_id,''),` + runUsageEvidence + `
	FROM direct_turns r JOIN direct_chats s ON s.id=r.chat_id
	JOIN bots b ON b.id=s.bot_id AND b.workspace_id=s.workspace_id
	LEFT JOIN visible_direct_messages m ON m.chat_id=s.id AND m.sequence=r.input_sequence
	JOIN (SELECT id,route_json->>'$.provider_id' AS provider_id,COALESCE(route_json->>'$.account_id','') AS account_id,
		COALESCE(route_json->>'$.model','') AS model FROM direct_turns) route ON route.id=r.id
	LEFT JOIN projects p ON p.id=s.project_id
	LEFT JOIN retired_direct_chats h ON h.chat_id=s.id
	LEFT JOIN provider_accounts pa ON pa.id=route.account_id AND pa.provider_id=route.provider_id
	WHERE s.workspace_id=? AND s.owner_id=? AND r.receipt_json<>'null'`

func (r repository) UsageReceipts(q domain.UsageQuery, visit func(domain.UsageReceipt)) error {
	names := make(map[string]string)
	modelName := func(name string) string {
		if value, ok := names[name]; ok {
			return value
		}
		value := name
		if len(name) > 512 || strings.Contains(name, "://") || strings.HasPrefix(name, "/") || strings.Contains(name, `\`) || strings.IndexFunc(name, unicode.IsControl) >= 0 || domain.ContainsHistorySecret(name) {
			value = ""
		}
		names[name] = value
		return value
	}
	read := func(query string, args ...any) error {
		if query == directUsage {
			query, args = optionalFilter(query, "COALESCE(s.project_id,h.project_id)", q.ProjectID, args)
			query, args = optionalFilter(query, "r.session_id", q.SessionID, args)
		} else {
			query, args = optionalFilter(query, "s.project_id", q.ProjectID, args)
			query, args = optionalFilter(query, "s.channel_id", q.ChannelID, args)
			query, args = optionalFilter(query, "s.task_id", q.TaskID, args)
			query, args = optionalFilter(query, "s.member_id", q.MemberID, args)
			query, args = optionalFilter(query, "s.id", q.SessionID, args)
		}
		if q.RunID != "" {
			query, args = optionalFilter(query, "r.id", q.RunID, args)
		}
		rows, err := r.tx.QueryContext(r.ctx, query, args...)
		if err != nil {
			return dbError(err)
		}
		defer rows.Close()
		for rows.Next() {
			var u domain.UsageReceipt
			var account *string
			if err := rows.Scan(&u.ProjectID, &u.ProjectName, &u.ChannelID, &u.ChannelName, &u.TaskID, &u.TaskTitle,
				&u.MemberID, &u.MemberName, &u.SessionID, &u.DirectChatID, &u.BotID, &u.ProviderID, &account, &u.AccountName, &u.ID, &u.RunID, &u.MessageID, &u.ReplyMessageID,
				when(&u.Time), &u.Model, jsonInto(&u.Calls), jsonInto(&u.Usage), jsonInto(&u.Accounting)); err != nil {
				return dbError(err)
			}
			switch {
			case account == nil:
				u.AccountID, u.AccountName = domain.ID("legacy:"+u.ProviderID), "历史未分类"
			case *account == "":
				u.AccountID, u.AccountName = domain.ID("host:"+u.ProviderID), "本机配置"
			default:
				u.AccountID = domain.ID(*account)
				if u.AccountName == "" {
					u.AccountName = "已移除账号"
					if q.Summary == "" {
						u.AccountName += " · " + (*account)[:min(8, len(*account))]
					}
				}
			}
			if q.Summary == domain.UsageByModel {
				u.Model = modelName(u.Model)
				for i := range u.Calls {
					u.Calls[i].Model = modelName(u.Calls[i].Model)
				}
			}
			visit(u)
		}
		return dbError(rows.Err())
	}
	if q.ChannelID == "" && q.MemberID == "" && q.TaskID == "" {
		if err := read(directUsage, defaultWorkspaceID, domain.LocalUser); err != nil {
			return err
		}
	}
	if q.RunID != "" {
		return read(turnUsage)
	}
	if err := read(turnUsage); err != nil {
		return err
	}
	return read(compactionUsage, domain.Platform)
}

func (r repository) UsageSummarySources(q domain.UsageQuery) (domain.UsageSummarySources, error) {
	var sources domain.UsageSummarySources
	if q.Summary == domain.UsageByAgent {
		rows, err := r.tx.QueryContext(r.ctx, `SELECT bm.member_id,b.id,b.name FROM bot_members bm
			JOIN bots b ON bm.bot_id=b.id WHERE b.workspace_id=?`, defaultWorkspaceID)
		if err != nil {
			return sources, dbError(err)
		}
		defer rows.Close()
		sources.Agents = make(map[domain.ID]domain.UsageAgent)
		for rows.Next() {
			var member domain.ID
			var agent domain.UsageAgent
			if err := rows.Scan(&member, &agent.BotID, &agent.Name); err != nil {
				return sources, dbError(err)
			}
			sources.Agents[member] = agent
		}
		if err := rows.Err(); err != nil {
			return sources, dbError(err)
		}
	}
	query := `SELECT t.assignee_member_id,COALESCE(a.turn_id,'') FROM tasks t
		JOIN attempts a ON a.id=t.completed_attempt_id AND a.task_id=t.id
		JOIN projects p ON p.id=t.project_id
		WHERE t.status='completed' AND p.workspace_id=?`
	query, args := optionalFilter(query, "t.assignee_member_id", q.MemberID, []any{defaultWorkspaceID})
	period := usage.CalendarPeriod(q)
	if !period.Start.IsZero() {
		query += " AND t.completed_at>=?"
		args = append(args, stamp(period.Start))
	}
	if !period.End.IsZero() {
		query += " AND t.completed_at<?"
		args = append(args, stamp(period.End))
	}
	completions, err := readList(r, func(row scanner) (task domain.UsageCompletion, err error) {
		err = row.Scan(&task.MemberID, &task.TurnID)
		return
	}, query, args...)
	sources.Completions = completions
	return sources, err
}
