package store

import (
	"strings"

	"agentworkspace/internal/domain"
)

const changesSchema = `
CREATE TABLE IF NOT EXISTS run_changes (
	turn_id TEXT PRIMARY KEY NOT NULL,
	project_id TEXT NOT NULL,
	channel_id TEXT NOT NULL,
	attempt_id TEXT,
	reply_message_id TEXT NOT NULL,
	source TEXT NOT NULL,
	revision TEXT NOT NULL,
	files_json TEXT NOT NULL CHECK(json_valid(files_json) AND json_array_length(files_json)>0),
	partial INTEGER NOT NULL,
	created_at TEXT NOT NULL,
	FOREIGN KEY(turn_id,project_id,channel_id) REFERENCES turns(id,project_id,channel_id) ON DELETE CASCADE,
	FOREIGN KEY(attempt_id,project_id,channel_id) REFERENCES attempts(id,project_id,channel_id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_changes_project ON run_changes(project_id,created_at,turn_id);
CREATE INDEX IF NOT EXISTS idx_changes_reply ON run_changes(project_id,channel_id,reply_message_id);
CREATE TABLE IF NOT EXISTS run_change_patches (
	turn_id TEXT NOT NULL REFERENCES run_changes(turn_id) ON DELETE CASCADE,
	file_key TEXT NOT NULL,
	patch TEXT NOT NULL,
	partial INTEGER NOT NULL,
	PRIMARY KEY(turn_id,file_key)
) STRICT, WITHOUT ROWID;`

func (r repository) InsertRunChanges(c domain.RunChanges) error {
	if err := r.exec(`INSERT INTO run_changes(turn_id,project_id,channel_id,attempt_id,reply_message_id,
		source,revision,files_json,partial,created_at) VALUES (?,?,?,?,COALESCE(NULLIF(?,''),(
			SELECT json_extract(a.payload_json,'$.message_id') FROM audit_events a
			WHERE `+runAuditScope+` AND a.event_type='run_message' ORDER BY a.seq DESC LIMIT 1),(
			SELECT m.id FROM decisions d
			JOIN turns t ON t.id=d.author_turn_id AND t.task_id=d.task_id AND t.member_id=d.author_member_id
			JOIN attempts r ON r.id=?4 AND r.turn_id=t.id AND r.task_id=d.task_id
				AND r.task_revision=d.task_revision AND r.assignment_id=d.assignment_id
			JOIN messages m ON m.id=d.source_message_id AND m.project_id=d.project_id AND m.channel_id=d.channel_id
				AND m.task_id=d.task_id AND m.sender_id=d.author_member_id AND m.source_kind='member'
			WHERE d.project_id=?2 AND d.channel_id=?3 AND d.author_turn_id=?1 AND d.author_member_id=?9
				AND d.kind='decision' AND d.owner_member_id=d.author_member_id
			ORDER BY m.sequence DESC LIMIT 1),''),
			?,?,?,?,?)`, c.RunID, c.ProjectID, c.ChannelID, nullZero(c.AttemptID), c.ReplyMessageID,
		c.RunID, c.ProjectID, c.ChannelID, c.MemberID, c.Source, c.Revision, asJSON(c.Files), c.Partial, stamp(c.CreatedAt)); err != nil {
		return err
	}
	for _, file := range c.Files {
		if err := r.exec(`INSERT INTO run_change_patches(turn_id,file_key,patch,partial) VALUES (?,?,?,?)`,
			c.RunID, file.Key, file.Patch, file.Partial); err != nil {
			return err
		}
	}
	return nil
}

const visibleChanges = ` FROM run_changes x
	JOIN projects p ON p.id=x.project_id AND p.archived_at IS NULL
	JOIN channels c ON c.id=x.channel_id AND c.project_id=x.project_id AND c.archived_at IS NULL
	JOIN turns t ON t.id=x.turn_id AND t.project_id=x.project_id AND t.channel_id=x.channel_id
	LEFT JOIN attempts a ON a.id=x.attempt_id AND a.turn_id=t.id AND a.task_id=t.task_id`

func (r repository) ProjectVersionWriters(turn domain.Turn) (map[string]domain.ProjectFileVersion, error) {
	writers := make(map[string]domain.ProjectFileVersion)
	rows, err := r.tx.QueryContext(r.ctx, `SELECT v.key,x.turn_id,m.name,v.value,x.created_at<?5
		FROM root_budget_deliveries q
		JOIN messages origin ON origin.id=q.root_message_id
		JOIN run_changes x ON x.project_id=q.project_id AND x.channel_id=q.channel_id AND x.created_at>=origin.created_at
		JOIN turns t ON t.id=x.turn_id AND t.project_id=q.project_id AND t.channel_id=q.channel_id
		JOIN root_budget_deliveries b ON b.delivery_id=t.delivery_id AND b.project_id=q.project_id AND b.channel_id=q.channel_id
		JOIN channel_members m ON m.id=t.member_id AND m.project_id=t.project_id AND m.channel_id=t.channel_id
		CROSS JOIN audit_events e INDEXED BY idx_audit_events_entity ON e.entity_type='turn' AND e.entity_id=t.id
			AND e.project_id=t.project_id AND e.channel_id=t.channel_id AND e.actor_id=t.member_id
			AND e.event_type='project_versions_applied'
		CROSS JOIN json_each(e.payload_json) v
		WHERE q.project_id=?1 AND q.channel_id=?2 AND q.delivery_id=?3 AND q.recipient_id=?4
			AND (x.created_at>=?5 OR b.root_message_id=q.root_message_id)
		ORDER BY e.seq`, turn.ProjectID, turn.ChannelID, turn.DeliveryID, turn.MemberID, stamp(turn.CreatedAt))
	if err != nil {
		return nil, dbError(err)
	}
	defer rows.Close()
	for rows.Next() {
		var file string
		var version domain.ProjectFileVersion
		if err := rows.Scan(&file, &version.RunID, &version.MemberName, &version.Version, &version.BeforeStart); err != nil {
			return nil, dbError(err)
		}
		writers[file] = version
	}
	return writers, dbError(rows.Err())
}

func (r repository) RelatedProjectJournals(turn domain.Turn) ([]domain.TurnExecutionRoot, error) {
	return readList(r, scanTurnExecutionRoot, `SELECT r.turn_id,r.node_id,r.resource_key,r.project_id,r.channel_id,
		'',r.member_id,r.source_root_id,'',r.resolved_root,r.created_at,0
		FROM root_budget_deliveries q
		JOIN root_budget_deliveries b ON b.project_id=q.project_id AND b.channel_id=q.channel_id AND b.root_message_id=q.root_message_id
		JOIN turns t ON t.delivery_id=b.delivery_id AND t.project_id=b.project_id AND t.channel_id=b.channel_id AND t.member_id=b.recipient_id
		JOIN turn_execution_roots r ON r.turn_id=t.id AND r.member_id=t.member_id AND r.source_root_id=t.project_id
		JOIN projects p ON p.id=t.project_id AND p.node_id=r.node_id
		WHERE q.project_id=? AND q.channel_id=? AND q.delivery_id=? AND q.recipient_id=? AND t.id<>?
			AND t.task_id IS NULL AND r.resource_key<>p.root_resource_key AND r.resolved_root<>p.root_path
			AND (t.state IN `+activeRunStates+` OR t.state IN ('failed_reconciled','aborted_after_crash'))`,
		turn.ProjectID, turn.ChannelID, turn.DeliveryID, turn.MemberID, turn.ID)
}

func (r repository) Changes(scope domain.Scope, q domain.ChangesQuery) (domain.Page[domain.RunChanges], error) {
	query := `SELECT x.project_id,x.channel_id,c.name,x.turn_id,COALESCE(x.attempt_id,''),COALESCE(t.task_id,''),COALESCE(k.title,''),t.member_id,m.name,d.message_id,
		x.reply_message_id,x.created_at,x.source,t.state,COALESCE(a.worktree_base_commit,''),x.revision,COALESCE(a.worktree_state,''),x.files_json,x.partial` +
		visibleChanges + `
		LEFT JOIN tasks k ON k.id=t.task_id AND k.project_id=t.project_id AND k.channel_id=t.channel_id
		JOIN channel_members m ON m.id=t.member_id AND m.project_id=t.project_id AND m.channel_id=t.channel_id
		JOIN deliveries d ON d.id=t.delivery_id AND d.project_id=t.project_id AND d.channel_id=t.channel_id
		WHERE x.project_id=?`
	query, args := optionalFilter(query, "x.channel_id", scope.ChannelID, []any{scope.ProjectID})
	query, args = optionalFilter(query, "t.task_id", q.TaskID, args)
	query, args = optionalFilter(query, "x.turn_id", q.RunID, args)
	if len(q.MessageIDs) > 0 {
		query += " AND x.reply_message_id IN (" + placeholders(len(q.MessageIDs)) + ")"
		for _, id := range q.MessageIDs {
			args = append(args, id)
		}
	}
	page, err := readPage(r, func(row scanner) (c domain.RunChanges, err error) {
		err = row.Scan(&c.ProjectID, &c.ChannelID, &c.ChannelName, &c.RunID, &c.AttemptID, &c.TaskID, &c.TaskTitle,
			&c.MemberID, &c.MemberName, &c.TriggerMessageID,
			&c.ReplyMessageID, when(&c.CreatedAt), &c.Source, &c.RunState, &c.BaseCommit, &c.Revision, &c.WorktreeState, jsonInto(&c.Files), &c.Partial)
		return
	}, q.PageQuery, func(c domain.RunChanges) []string { return timeKey(c.CreatedAt, c.RunID) }, query, "x.created_at, x.turn_id", args...)
	if err != nil {
		return page, err
	}
	var ids []domain.ID
	byRun := make(map[domain.ID]*domain.RunChanges)
	for i := range page.Items {
		c := &page.Items[i]
		c.Attribution = "isolated"
		for j := range c.Files {
			switch c.Files[j].Attribution {
			case "isolated":
			case "conflict":
				c.Attribution = "conflict"
			default:
				c.Files[j].Attribution = "observed"
				if c.Attribution != "conflict" {
					c.Attribution = "observed"
				}
			}
		}
		if c.WorktreeState != "" {
			ids = append(ids, c.RunID)
			byRun[c.RunID] = c
		}
	}
	if len(ids) == 0 {
		return page, nil
	}
	destinations, err := r.worktreeDestinations(ids)
	if err != nil {
		return domain.Page[domain.RunChanges]{}, err
	}
	for _, row := range destinations {
		c := byRun[row.run]
		app := row.application
		branch := strings.TrimPrefix(app.Branch, "refs/heads/")
		if row.attempt == c.AttemptID {
			c.Application, c.Branch = app.State, branch
		} else if app.State == domain.WorktreeApplicationConfirmed || app.State == domain.WorktreeApplicationApplied && app.Commit != "" && branch != "" {
			c.Continuation = &domain.WorktreeDestination{AttemptID: row.attempt, Application: app.State, Branch: branch}
		}
	}
	return page, nil
}

type changeApplication struct {
	run, attempt domain.ID
	application  domain.WorktreeApplication
}

func (r repository) worktreeDestinations(ids []domain.ID) ([]changeApplication, error) {
	return readList(r, func(row scanner) (v changeApplication, err error) {
		err = row.Scan(&v.run, &v.attempt, jsonInto(&v.application))
		return
	}, `WITH RECURSIVE lineage(source,attempt,revision,owner,base) AS (
		SELECT x.turn_id,x.attempt_id,x.revision,x.attempt_id,a.worktree_base_commit FROM json_each(?) ids
		CROSS JOIN run_changes x ON x.turn_id=ids.value
		JOIN attempts a ON a.id=x.attempt_id
		UNION
		SELECT l.source,s.tree_id,s.revision,l.owner,s.target_commit FROM lineage l
		CROSS JOIN worktree_syncs s ON s.previous_tree_id=l.attempt AND s.previous_revision=l.revision
			AND s.attempt_id=l.owner AND s.original_tree_id=l.owner AND s.repository_id=s.project_id AND s.status<>'pending'
		JOIN audit_events seal INDEXED BY idx_audit_events_entity ON seal.entity_type='worktree'
			AND seal.entity_id=s.tree_id AND seal.project_id=s.project_id AND seal.channel_id=s.channel_id
			AND seal.event_type='worktree_seal' AND seal.actor_id='user' AND seal.payload_json->>'revision'=s.revision
			AND seal.payload_json->>'base_commit'=s.target_commit AND seal.payload_json->>'tree'=s.result_tree
		JOIN audit_events sync INDEXED BY idx_audit_events_entity ON sync.entity_type='worktree' AND sync.entity_id=s.previous_tree_id
			AND sync.project_id=s.project_id AND sync.channel_id=s.channel_id AND sync.actor_id='user' AND sync.event_type='worktree_synchronized'
			AND sync.payload_json->>'tree_id'=s.tree_id AND sync.payload_json->>'repository_id'=s.repository_id
			AND sync.payload_json->>'revision'=s.revision AND sync.payload_json->>'attempt_id'=s.attempt_id
		UNION
		SELECT l.source,a.id,e.payload_json->>'revision',a.id,a.worktree_base_commit FROM lineage l
		CROSS JOIN audit_events e INDEXED BY idx_audit_events_entity
			ON e.entity_type='worktree' AND e.entity_id=l.attempt AND e.event_type='worktree_continued'
			AND e.payload_json->>'source_revision'=l.revision
		JOIN run_changes x ON x.turn_id=l.source AND x.source='worktree'
			AND x.project_id=e.project_id AND x.channel_id=e.channel_id
		JOIN attempts first ON first.id=x.attempt_id
		JOIN attempts a ON a.id=e.payload_json->>'attempt_id' AND a.state='succeeded'
			AND a.project_id=x.project_id AND a.channel_id=x.channel_id
			AND a.task_id=first.task_id AND a.task_revision=first.task_revision
			AND a.worktree_base_commit=l.base
		JOIN turns t ON t.id=a.turn_id AND t.task_id=a.task_id AND t.member_id=e.actor_id AND t.state='succeeded'
			AND t.project_id=x.project_id AND t.channel_id=x.channel_id
		JOIN audit_events origin INDEXED BY idx_audit_events_entity ON origin.entity_type='worktree'
			AND origin.entity_id=a.id AND origin.event_type='worktree_answer_source' AND origin.seq<e.seq
			AND origin.actor_id=t.member_id AND origin.project_id=t.project_id AND origin.channel_id=t.channel_id
			AND origin.payload_json->>'continued_from'=l.owner
		JOIN turn_execution_roots root ON root.turn_id=a.turn_id AND root.attempt_id=a.id AND root.member_id=t.member_id
			AND root.project_id=x.project_id AND root.channel_id=x.channel_id AND root.delegation_id IS NULL
		JOIN turn_execution_roots prior ON prior.turn_id=x.turn_id AND prior.attempt_id=x.attempt_id
			AND prior.node_id=root.node_id AND prior.resource_key=root.resource_key AND prior.resolved_root=root.resolved_root
		JOIN audit_events seal INDEXED BY idx_audit_events_entity ON seal.entity_type='worktree'
			AND seal.entity_id=a.id AND seal.event_type='worktree_seal' AND seal.seq<e.seq
			AND seal.actor_id=e.actor_id AND seal.project_id=e.project_id AND seal.channel_id=e.channel_id
			AND seal.payload_json->>'revision'=e.payload_json->>'revision'
	)
	SELECT l.source,l.attempt,app.payload_json FROM lineage l
	CROSS JOIN run_changes x ON x.turn_id=l.source
	CROSS JOIN audit_events app ON app.seq=(
		SELECT seq FROM audit_events INDEXED BY idx_audit_events_entity
		WHERE entity_type='worktree' AND entity_id=l.attempt AND event_type='worktree_application'
			AND project_id=x.project_id AND channel_id=x.channel_id AND actor_id='user'
		ORDER BY seq DESC LIMIT 1)
	WHERE app.payload_json->>'revision'=l.revision`, jsonArray(ids))
}

func (r repository) ChangeFile(project, run domain.ID, key string) (domain.WorktreeDiffPage, error) {
	return readOne(r, func(row scanner) (page domain.WorktreeDiffPage, err error) {
		err = row.Scan(&page.Patch, &page.Partial)
		return
	}, `SELECT f.patch,f.partial`+visibleChanges+`
		JOIN run_change_patches f ON f.turn_id=x.turn_id
		WHERE x.project_id=? AND x.turn_id=? AND f.file_key=?`, project, run, key)
}

func (r repository) LatestProjectTurn(projectID domain.ID) (domain.Turn, error) {
	return readOne(r, scanTurn, `SELECT t.id,t.project_id,t.channel_id,COALESCE(t.task_id,''),t.context_through,COALESCE(t.session_id,''),t.member_id,t.delivery_id,t.wakeup_id,
		t.claim_token,t.state,t.external_pid,t.external_pgid,t.external_process_started_at,t.external_boot_id,t.native_session_id,t.receipt_json,t.reason,
		t.reply_message_id,t.accepted_at,t.cancel_requested_at,t.created_at,t.updated_at,
		CASE WHEN t.state IN ('unknown','failed_reconciled','aborted_after_crash') THEN `+confirmedExit+` END
		FROM turns t
		JOIN projects p ON p.id=t.project_id AND p.archived_at IS NULL
		JOIN channels c ON c.id=t.channel_id AND c.project_id=t.project_id AND c.archived_at IS NULL
		WHERE t.project_id=?
		ORDER BY t.created_at DESC,t.id DESC LIMIT 1`, projectID)
}

func (r repository) RunChangePatches(projectID, runID domain.ID) (map[string]domain.WorktreeDiffPage, error) {
	patches := make(map[string]domain.WorktreeDiffPage)
	rows, err := r.tx.QueryContext(r.ctx, `SELECT f.file_key,f.patch,f.partial`+visibleChanges+`
		JOIN run_change_patches f ON f.turn_id=x.turn_id
		WHERE x.project_id=? AND x.turn_id=?`, projectID, runID)
	if err != nil {
		return nil, dbError(err)
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var page domain.WorktreeDiffPage
		if err := rows.Scan(&key, &page.Patch, &page.Partial); err != nil {
			return nil, dbError(err)
		}
		patches[key] = page
	}
	return patches, dbError(rows.Err())
}
