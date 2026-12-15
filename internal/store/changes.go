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
	grant_id TEXT REFERENCES workspace_grants(id) ON DELETE CASCADE,
	reply_message_id TEXT NOT NULL,
	source TEXT NOT NULL,
	revision TEXT NOT NULL,
	files_json TEXT NOT NULL CHECK(json_valid(files_json) AND json_array_length(files_json)>0),
	partial INTEGER NOT NULL,
	created_at TEXT NOT NULL,
	CHECK((attempt_id IS NOT NULL AND grant_id IS NOT NULL) OR
		(attempt_id IS NULL AND grant_id IS NULL AND source='native')),
	FOREIGN KEY(turn_id,project_id,channel_id) REFERENCES turns(id,project_id,channel_id) ON DELETE CASCADE,
	FOREIGN KEY(attempt_id,project_id,channel_id) REFERENCES attempts(id,project_id,channel_id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_changes_project ON run_changes(project_id,created_at,turn_id);
CREATE INDEX IF NOT EXISTS idx_changes_reply ON run_changes(project_id,channel_id,reply_message_id);
CREATE TABLE IF NOT EXISTS run_change_grants (
	turn_id TEXT NOT NULL REFERENCES run_changes(turn_id) ON DELETE CASCADE,
	grant_id TEXT NOT NULL,
	PRIMARY KEY(turn_id,grant_id)
) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS run_change_patches (
	turn_id TEXT NOT NULL REFERENCES run_changes(turn_id) ON DELETE CASCADE,
	file_key TEXT NOT NULL,
	patch TEXT NOT NULL,
	partial INTEGER NOT NULL,
	PRIMARY KEY(turn_id,file_key)
) STRICT, WITHOUT ROWID;`

func (r repository) InsertRunChanges(c domain.RunChanges, grantID domain.ID, additional ...domain.ID) error {
	if err := r.exec(`INSERT INTO run_changes(turn_id,project_id,channel_id,attempt_id,grant_id,reply_message_id,
		source,revision,files_json,partial,created_at) VALUES (?,?,?,?,?,COALESCE(NULLIF(?,''),(
			SELECT json_extract(a.payload_json,'$.message_id') FROM audit_events a
			WHERE `+runAuditScope+` AND a.event_type='run_message' ORDER BY a.seq DESC LIMIT 1),(
			SELECT m.id FROM decisions d
			JOIN turns t ON t.id=d.author_turn_id AND t.task_id=d.task_id AND t.member_id=d.author_member_id
			JOIN attempts r ON r.id=?4 AND r.turn_id=t.id AND r.task_id=d.task_id
				AND r.task_revision=d.task_revision AND r.assignment_id=d.assignment_id
			JOIN messages m ON m.id=d.source_message_id AND m.project_id=d.project_id AND m.channel_id=d.channel_id
				AND m.task_id=d.task_id AND m.sender_id=d.author_member_id AND m.source_kind='member'
			WHERE d.project_id=?2 AND d.channel_id=?3 AND d.author_turn_id=?1 AND d.author_member_id=?10
				AND d.kind='decision' AND d.owner_member_id=d.author_member_id
			ORDER BY m.sequence DESC LIMIT 1),''),
			?,?,?,?,?)`, c.RunID, c.ProjectID, c.ChannelID, nullZero(c.AttemptID), nullZero(grantID), c.ReplyMessageID,
		c.RunID, c.ProjectID, c.ChannelID, c.MemberID, c.Source, c.Revision, asJSON(c.Files), c.Partial, stamp(c.CreatedAt)); err != nil {
		return err
	}
	for _, grant := range additional {
		if err := r.exec(`INSERT INTO run_change_grants(turn_id,grant_id) VALUES (?,?)`, c.RunID, grant); err != nil {
			return err
		}
	}
	for _, file := range c.Files {
		if err := r.exec(`INSERT INTO run_change_patches(turn_id,file_key,patch,partial) VALUES (?,?,?,?)`,
			c.RunID, file.Key, file.Patch, file.Partial); err != nil {
			return err
		}
	}
	return nil
}

const extraChangeGrantsVisible = `NOT EXISTS (SELECT 1 FROM run_change_grants other LEFT JOIN workspace_grants extra
			ON extra.id=other.grant_id AND extra.project_id=t.project_id AND extra.channel_id=t.channel_id
			AND extra.member_id=t.member_id AND extra.status='active'
			WHERE other.turn_id=t.id AND extra.id IS NULL)`

const visibleChanges = ` FROM run_changes x
	JOIN projects p ON p.id=x.project_id AND p.archived_at IS NULL
	JOIN channels c ON c.id=x.channel_id AND c.project_id=x.project_id AND c.archived_at IS NULL
	JOIN turns t ON t.id=x.turn_id AND t.project_id=x.project_id AND t.channel_id=x.channel_id
	LEFT JOIN attempts a ON a.id=x.attempt_id AND a.turn_id=t.id AND a.task_id=t.task_id
	LEFT JOIN workspace_grants g ON g.id=x.grant_id AND g.project_id=t.project_id AND g.channel_id=t.channel_id
		AND g.status='active' AND (g.member_id=t.member_id OR (
			x.source='workspace' AND g.scope='read_write' AND EXISTS (
				SELECT 1 FROM turn_execution_roots er
				JOIN task_work_delegations w ON w.id=er.delegation_id AND w.owner_member_id=g.member_id
					AND w.task_id=t.task_id AND w.assignment_id=a.assignment_id AND w.task_revision=a.task_revision
					AND w.member_id=t.member_id AND w.delivery_id=t.delivery_id
				JOIN task_delegation_directory_reads dr ON dr.delegation_id=w.id AND dr.grant_id=g.id
					AND dr.writable=1 AND dr.root_key=er.resource_key AND dr.node_id=g.node_id
				WHERE er.turn_id=t.id AND er.attempt_id=a.id AND er.source_grant_id=g.id AND er.node_id=g.node_id)))
		AND ` + extraChangeGrantsVisible

const visibleChangeScope = ` WHERE x.project_id=? AND ((a.id IS NOT NULL AND g.id IS NOT NULL)
		OR (x.attempt_id IS NULL AND t.task_id IS NULL))`

func (r repository) Changes(scope domain.Scope, q domain.ChangesQuery) (domain.Page[domain.RunChanges], error) {
	query := `SELECT x.project_id,x.channel_id,c.name,x.turn_id,COALESCE(x.attempt_id,''),COALESCE(t.task_id,''),COALESCE(k.title,''),t.member_id,m.name,d.message_id,
		x.reply_message_id,x.created_at,x.source,t.state,COALESCE(a.worktree_base_commit,''),x.revision,COALESCE(a.worktree_state,''),x.files_json,x.partial` +
		visibleChanges + `
		LEFT JOIN tasks k ON k.id=t.task_id AND k.project_id=t.project_id AND k.channel_id=t.channel_id
		JOIN channel_members m ON m.id=t.member_id AND m.project_id=t.project_id AND m.channel_id=t.channel_id
		JOIN deliveries d ON d.id=t.delivery_id AND d.project_id=t.project_id AND d.channel_id=t.channel_id` + visibleChangeScope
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
		switch c.Source {
		case "native":
			c.Attribution = "observed"
		case "workspace":
			c.Attribution = "confirmed"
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
	}, `WITH RECURSIVE lineage(source,attempt,revision) AS (
		SELECT x.turn_id,x.attempt_id,x.revision FROM json_each(?) ids
		CROSS JOIN run_changes x ON x.turn_id=ids.value
		UNION
		SELECT l.source,a.id,e.payload_json->>'revision' FROM lineage l
		CROSS JOIN audit_events e INDEXED BY idx_audit_events_entity
			ON e.entity_type='worktree' AND e.entity_id=l.attempt AND e.event_type='worktree_continued'
			AND e.payload_json->>'source_revision'=l.revision
		JOIN run_changes x ON x.turn_id=l.source AND x.source='worktree'
			AND x.project_id=e.project_id AND x.channel_id=e.channel_id
		JOIN attempts first ON first.id=x.attempt_id
		JOIN attempts a ON a.id=e.payload_json->>'attempt_id' AND a.state='succeeded'
			AND a.project_id=x.project_id AND a.channel_id=x.channel_id
			AND a.task_id=first.task_id AND a.task_revision=first.task_revision AND a.assignment_id=first.assignment_id
			AND a.worktree_base_commit=first.worktree_base_commit
		JOIN workspace_grants g ON g.id=x.grant_id AND g.member_id=e.actor_id AND g.status='active' AND g.scope='read_write'
		JOIN turns t ON t.id=a.turn_id AND t.task_id=a.task_id AND t.member_id=g.member_id AND t.state='succeeded'
			AND t.project_id=x.project_id AND t.channel_id=x.channel_id AND `+extraChangeGrantsVisible+`
		JOIN turn_execution_roots root ON root.turn_id=a.turn_id AND root.attempt_id=a.id AND root.member_id=g.member_id
			AND root.project_id=x.project_id AND root.channel_id=x.channel_id
			AND root.source_grant_id=g.id AND root.delegation_id IS NULL
			AND root.node_id=g.node_id AND root.resource_key=g.resource_key AND root.resolved_root=g.resolved_root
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
		JOIN run_change_patches f ON f.turn_id=x.turn_id`+visibleChangeScope+` AND x.turn_id=? AND f.file_key=?`, project, run, key)
}
