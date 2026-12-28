package store

import (
	"time"

	"agentworkspace/internal/domain"
)

const inspectionSchema = `
CREATE TABLE IF NOT EXISTS inspection_grants (
	id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL,
	channel_id TEXT NOT NULL,
	bot_id TEXT NOT NULL,
	root_key TEXT NOT NULL,
	target TEXT NOT NULL CHECK(json_valid(target)),
	created_at TEXT NOT NULL,
	revoked_at TEXT,
	FOREIGN KEY(channel_id,project_id) REFERENCES channels(id,project_id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
CREATE UNIQUE INDEX IF NOT EXISTS inspection_grant_active ON inspection_grants(project_id,bot_id) WHERE revoked_at IS NULL;
CREATE TRIGGER IF NOT EXISTS revoke_archived_project_inspection AFTER UPDATE OF archived_at ON projects
WHEN OLD.archived_at IS NULL AND NEW.archived_at IS NOT NULL BEGIN
	UPDATE inspection_grants SET revoked_at=NEW.archived_at WHERE project_id=NEW.id AND revoked_at IS NULL;
END;
CREATE TRIGGER IF NOT EXISTS revoke_archived_channel_inspection AFTER UPDATE OF archived_at ON channels
WHEN OLD.archived_at IS NULL AND NEW.archived_at IS NOT NULL BEGIN
	UPDATE inspection_grants SET revoked_at=NEW.archived_at WHERE channel_id=NEW.id AND revoked_at IS NULL;
END;
CREATE TRIGGER IF NOT EXISTS revoke_changed_member_inspection AFTER UPDATE OF status,provider_id,model ON channel_members
WHEN OLD.status<>NEW.status OR OLD.provider_id<>NEW.provider_id OR OLD.model<>NEW.model BEGIN
	UPDATE inspection_grants SET revoked_at=strftime('%Y-%m-%dT%H:%M:%f000000Z','now')
		WHERE project_id=NEW.project_id AND target->>'$.member_id'=NEW.id AND revoked_at IS NULL;
END;
CREATE TABLE IF NOT EXISTS inspections (
	id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL,
	grant_id TEXT NOT NULL,
	started_at TEXT NOT NULL,
	result TEXT NOT NULL CHECK(json_valid(result))
) STRICT, WITHOUT ROWID;
CREATE UNIQUE INDEX IF NOT EXISTS inspection_in_flight ON inspections(grant_id) WHERE result->>'$.state'='running';
CREATE INDEX IF NOT EXISTS inspection_history ON inspections(started_at,id);
CREATE TABLE IF NOT EXISTS suggestions (
	id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	source_channel_id TEXT,
	root_key TEXT NOT NULL,
	last_seen_at TEXT NOT NULL,
	deferred_until TEXT,
	item TEXT NOT NULL CHECK(json_valid(item)),
	FOREIGN KEY(source_channel_id,project_id) REFERENCES channels(id,project_id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS suggestion_discoveries (
	suggestion_id TEXT NOT NULL REFERENCES suggestions(id) ON DELETE CASCADE,
	inspection_id TEXT NOT NULL REFERENCES inspections(id) ON DELETE CASCADE,
	seen_at TEXT NOT NULL,
	PRIMARY KEY(suggestion_id,inspection_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS discovery_history ON suggestion_discoveries(suggestion_id,seen_at,inspection_id);
CREATE INDEX IF NOT EXISTS inspection_discoveries ON suggestion_discoveries(inspection_id,suggestion_id);
CREATE INDEX IF NOT EXISTS suggestion_history ON suggestions(last_seen_at,id);
CREATE UNIQUE INDEX IF NOT EXISTS suggestion_task ON suggestions(item->>'$.task_id') WHERE item->>'$.task_id' IS NOT NULL;
`

const inspectionGrantSelect = `SELECT g.id,g.root_key,g.target,g.created_at,g.revoked_at FROM inspection_grants g
	JOIN projects p ON p.id=g.project_id WHERE p.workspace_id=?`

func scanInspectionGrant(row scanner) (g domain.InspectionGrant, err error) {
	err = row.Scan(&g.ID, &g.RootKey, jsonInto(&g.InspectionTarget), when(&g.CreatedAt), maybeWhen(&g.RevokedAt))
	return
}

func (r repository) InspectionGrants() ([]domain.InspectionGrant, error) {
	return readList(r, scanInspectionGrant, inspectionGrantSelect+` AND g.revoked_at IS NULL ORDER BY g.created_at DESC,g.id`, defaultWorkspaceID)
}

func (r repository) InspectionGrant(id domain.ID) (domain.InspectionGrant, error) {
	return readOne(r, scanInspectionGrant, inspectionGrantSelect+` AND g.id=?`, defaultWorkspaceID, id)
}

func (r repository) ActiveInspectionGrant(project, bot domain.ID) (domain.InspectionGrant, error) {
	return readOne(r, scanInspectionGrant, inspectionGrantSelect+` AND g.project_id=? AND g.bot_id=? AND g.revoked_at IS NULL`, defaultWorkspaceID, project, bot)
}

func (r repository) InsertInspectionGrant(g domain.InspectionGrant) error {
	return r.exec(`INSERT INTO inspection_grants(id,project_id,channel_id,bot_id,root_key,target,created_at) VALUES(?,?,?,?,?,?,?)`,
		g.ID, g.ProjectID, g.ChannelID, g.BotID, g.RootKey, asJSON(g.InspectionTarget), stamp(g.CreatedAt))
}

func (r repository) RevokeInspection(id domain.ID, at time.Time) error {
	return r.change(`UPDATE inspection_grants SET revoked_at=? WHERE id=? AND revoked_at IS NULL`, domain.Conflict, stamp(at), id)
}

const inspectionSelect = `SELECT i.result,b.state,b.actual,b.estimated FROM inspections i
	JOIN budget_charges b ON b.turn_id=i.id JOIN projects p ON p.id=i.project_id WHERE p.workspace_id=?`

func scanInspection(row scanner) (in domain.Inspection, err error) {
	var state string
	var actual, estimated float64
	err = row.Scan(jsonInto(&in), &state, &actual, &estimated)
	in.PendingCharge = state == "pending"
	if state == "settled" {
		if estimated > 0 {
			estimated /= 1e6
			in.EstimatedUSD = &estimated
		}
		if estimated == 0 || actual > 0 {
			actual /= 1e6
			in.ActualUSD = &actual
		}
	}
	return
}

func (r repository) Inspection(id domain.ID) (domain.Inspection, error) {
	return readOne(r, scanInspection, inspectionSelect+` AND i.id=?`, defaultWorkspaceID, id)
}

func (r repository) Inspections(project domain.ID, q domain.PageQuery) (domain.Page[domain.Inspection], error) {
	query, args := optionalFilter(inspectionSelect, "i.project_id", project, []any{defaultWorkspaceID})
	return readPage(r, scanInspection, q, func(i domain.Inspection) []string {
		return timeKey(i.StartedAt, i.ID)
	}, query, "i.started_at, i.id", args...)
}

const inspectingGrants = `SELECT grant_id FROM inspections WHERE result->>'$.state'='running'`
const inspectionSlotsFull = `EXISTS(` + inspectingGrants + ` LIMIT 1 OFFSET 1)`

func (r repository) InspectionCapacity(grant domain.ID) (running, full bool, err error) {
	err = dbError(r.tx.QueryRowContext(r.ctx, `SELECT ? IN (`+inspectingGrants+`),`+inspectionSlotsFull, grant).Scan(&running, &full))
	return
}

func (r repository) InsertInspection(in domain.Inspection) error {
	return r.change(`INSERT INTO inspections(id,project_id,grant_id,started_at,result)
		SELECT ?,?,?,?,? WHERE NOT `+inspectionSlotsFull, domain.Conflict, in.ID, in.ProjectID, in.GrantID, stamp(in.StartedAt), asJSON(in))
}

func (r repository) FinishInspection(in domain.Inspection, turn domain.Turn) error {
	if err := r.change(`UPDATE inspections SET result=? WHERE id=? AND result->>'$.state'='running'`, domain.Conflict, asJSON(in), in.ID); err != nil {
		return err
	}
	return r.finishBudget(turn)
}

func (r repository) RecoverInspections(at time.Time) error {
	if err := r.exec(`UPDATE budget_charges SET state='pending' WHERE state='reserved'
		AND turn_id IN (SELECT id FROM inspections WHERE result->>'$.state'='running')`); err != nil {
		return err
	}
	return r.exec(`UPDATE inspections SET result=json_set(result,'$.state','failed','$.finished_at',?,
		'$.error','服务重启，巡检已中断。请在工作区用量中核对费用') WHERE result->>'$.state'='running'`, stamp(at))
}

const suggestionSelect = `SELECT s.item,s.root_key FROM suggestions s JOIN projects p ON p.id=s.project_id WHERE p.workspace_id=?`

func scanSuggestion(row scanner) (s domain.Suggestion, err error) {
	err = row.Scan(jsonInto(&s), &s.RootKey)
	return
}

func scanSuggestionAt(at time.Time) decode[domain.Suggestion] {
	return func(row scanner) (domain.Suggestion, error) {
		s, err := scanSuggestion(row)
		if s.Until != nil && !s.Until.After(at) {
			s.Status, s.Until = domain.SuggestionPending, nil
		}
		return s, err
	}
}

func (r repository) InspectionReport(id domain.ID, at time.Time) (domain.InspectionReport, error) {
	in, err := r.Inspection(id)
	if err != nil {
		return domain.InspectionReport{}, err
	}
	items, err := readList(r, scanSuggestionAt(at), `SELECT s.item,s.root_key
		FROM suggestion_discoveries d JOIN suggestions s ON s.id=d.suggestion_id
		WHERE d.inspection_id=? AND s.project_id=? AND s.item->>'$.project_id'=s.project_id
		ORDER BY d.suggestion_id DESC LIMIT 8`, id, in.ProjectID)
	if err != nil {
		return domain.InspectionReport{}, err
	}
	return domain.InspectionReport{Inspection: in, Suggestions: items}, nil
}

func (r repository) Suggestion(id domain.ID) (domain.Suggestion, error) {
	return readOne(r, scanSuggestion, suggestionSelect+` AND s.id=?`, defaultWorkspaceID, id)
}

func (r repository) Suggestions(project domain.ID, status domain.SuggestionStatus, q domain.PageQuery, at time.Time) (domain.Page[domain.Suggestion], error) {
	query, args := optionalFilter(suggestionSelect, "s.project_id", project, []any{defaultWorkspaceID})
	if status != "" {
		query += ` AND CASE WHEN s.deferred_until<=? THEN 'pending' ELSE s.item->>'$.status' END=?`
		args = append(args, stamp(at), status)
	}
	return readPage(r, scanSuggestionAt(at), q, func(s domain.Suggestion) []string {
		return timeKey(s.LastSeenAt, s.ID)
	}, query, "s.last_seen_at, s.id", args...)
}

func (r repository) SaveSuggestion(s domain.Suggestion) error {
	return r.exec(`INSERT INTO suggestions(id,project_id,source_channel_id,root_key,last_seen_at,deferred_until,item) VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET last_seen_at=excluded.last_seen_at,deferred_until=excluded.deferred_until,item=excluded.item`,
		s.ID, s.ProjectID, nullZero(s.Evidence.ChannelID), s.RootKey, stamp(s.LastSeenAt), optionalTime(s.Until), asJSON(s))
}

func (r repository) RecordSuggestionDiscovery(id, inspection domain.ID, at time.Time) error {
	return r.exec(`INSERT INTO suggestion_discoveries(suggestion_id,inspection_id,seen_at) VALUES(?,?,?)`, id, inspection, stamp(at))
}

func (r repository) SuggestionDiscoveries(id domain.ID, q domain.PageQuery) (domain.Page[domain.SuggestionDiscovery], error) {
	return readPage(r, func(row scanner) (d domain.SuggestionDiscovery, err error) {
		err = row.Scan(&d.InspectionID, &d.BotID, &d.MemberID, &d.ChannelID, when(&d.SeenAt))
		return
	}, q, func(d domain.SuggestionDiscovery) []string { return timeKey(d.SeenAt, d.InspectionID) },
		`SELECT d.inspection_id,i.result->>'$.bot_id',i.result->>'$.member_id',i.result->>'$.channel_id',d.seen_at
		FROM suggestion_discoveries d JOIN inspections i ON i.id=d.inspection_id WHERE d.suggestion_id=?`,
		"d.seen_at, d.inspection_id", id)
}

func (r repository) InspectionExclusions(p domain.Project) ([]domain.InspectionRoot, error) {
	return readList(r, func(row scanner) (root domain.InspectionRoot, err error) {
		err = row.Scan(&root.Path, &root.ResourceKey)
		return
	}, `SELECT root_path,root_resource_key FROM projects WHERE node_id=?1 AND id<>?2 AND root_path<>''
		UNION SELECT root_path,resource_key FROM project_repositories WHERE node_id=?1 AND project_id<>?2 AND removed=0
		ORDER BY 1,2`, p.NodeID, p.ID)
}

func (r repository) InspectionSources(project domain.ID, check *domain.SuggestionEvidence) ([]domain.SuggestionEvidence, bool, error) {
	const tasks = `SELECT 'task',t.channel_id,t.id,'','',t.revision,
		CASE t.status WHEN 'handover_pending' THEN '等待交接' ELSE '未结束' END || ' · ' ||
		substr(t.title,1,120) || ' ' || substr(t.requirement,1,120)
		FROM tasks t JOIN channels c ON c.id=t.channel_id AND c.project_id=t.project_id
		WHERE t.project_id=? AND c.archived_at IS NULL AND t.status IN ('open','handover_pending')
		AND NOT EXISTS(SELECT 1 FROM suggestions s WHERE s.item->>'$.task_id'=t.id)`
	const failures = `SELECT 'failure',t.channel_id,COALESCE(m.subarea_id,''),m.id,'turn:'||t.id,0,
		CASE t.state WHEN 'not_started' THEN '执行未启动' WHEN 'truncated' THEN '执行中断'
		ELSE '执行失败' END || ' · ' || substr(t.reason,1,220)
		FROM turns t JOIN channels c ON c.id=t.channel_id AND c.project_id=t.project_id
		JOIN deliveries d ON d.id=t.delivery_id JOIN messages m ON m.id=d.message_id AND m.channel_id=c.id
		WHERE t.project_id=? AND c.archived_at IS NULL AND m.background=0
		AND t.state IN ('failed','not_started','failed_reconciled','truncated','aborted_after_crash')
		AND NOT EXISTS(SELECT 1 FROM turns newer WHERE newer.delivery_id=t.delivery_id
			AND (newer.created_at,newer.id)>(t.created_at,t.id))
		AND NOT EXISTS(SELECT 1 FROM delivery_recovery_actions a WHERE a.project_id=t.project_id
			AND a.channel_id=t.channel_id AND a.message_id=m.id AND (a.turn_id=t.id OR a.delivery_id=t.delivery_id OR a.created_at>=t.updated_at))
		AND NOT EXISTS(SELECT 1 FROM tasks x WHERE x.id=t.task_id AND x.status IN ('completed','cancelled'))`
	const routing = `SELECT 'failure',t.channel_id,COALESCE(m.subarea_id,''),m.id,'route:'||t.source_id,0,
		'消息未能投递 · '||substr(t.detail,1,220) FROM channel_dispatch_intents t
		JOIN messages m ON m.id=t.message_id JOIN channels c ON c.id=t.channel_id AND c.project_id=t.project_id
		WHERE t.project_id=? AND c.archived_at IS NULL AND m.background=0 AND t.state='unavailable' AND t.input_json IS NOT NULL
		AND NOT EXISTS(SELECT 1 FROM delivery_recovery_actions a WHERE a.id='route:'||t.source_id)
		AND t.source_id=(SELECT source_id FROM channel_dispatch_intents WHERE message_id=t.message_id AND input_json IS NOT NULL
			ORDER BY created_at DESC,source_id DESC LIMIT 1)`
	var sources []domain.SuggestionEvidence
	partial := false
	for _, source := range []struct {
		sql, kind, identity, order string
		limit                      int
	}{
		{tasks, "task", "t.id", "t.id", 16},
		{failures, "failure", "'turn:'||t.id", "t.id", 8},
		{routing, "failure", "'route:'||t.source_id", "t.source_id", 8},
	} {
		query, args := source.sql, []any{project}
		if check != nil {
			if source.kind != check.Kind {
				continue
			}
			id := check.TaskID
			if check.Kind == "failure" {
				id = check.FailureID
			}
			query, args = optionalFilter(query, source.identity, id, args)
		}
		query += " ORDER BY t.created_at DESC," + source.order + " DESC LIMIT ?"
		args = append(args, source.limit+1)
		rows, err := readList(r, func(row scanner) (e domain.SuggestionEvidence, err error) {
			err = row.Scan(&e.Kind, &e.ChannelID, &e.TaskID, &e.MessageID, &e.FailureID, &e.Revision, &e.Text)
			return
		}, query, args...)
		if err != nil {
			return nil, false, err
		}
		if len(rows) > source.limit {
			partial = true
			rows = rows[:source.limit]
		}
		sources = append(sources, rows...)
	}
	return sources, partial, nil
}
