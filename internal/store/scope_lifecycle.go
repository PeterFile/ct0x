package store

import (
	"database/sql"

	"agentworkspace/internal/domain"
)

func initializeScopeLifecycle(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, table := range []string{"projects", "channels"} {
		var exists bool
		err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name='archived_at')`, table).Scan(&exists)
		if err != nil {
			return err
		}
		if !exists {
			if _, err := tx.Exec(`ALTER TABLE ` + table + ` ADD COLUMN archived_at TEXT`); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func (r repository) SaveProjectMetadata(p domain.Project) error {
	return r.change(`UPDATE projects SET name=?, description=?, archived_at=? WHERE workspace_id=? AND id=?`,
		domain.NotFound, p.Name, p.Description, optionalTime(p.ArchivedAt), defaultWorkspaceID, p.ID)
}

func (r repository) SaveChannelMetadata(c domain.Channel) error {
	return r.change(`UPDATE channels SET name=?, description=?, archived_at=? WHERE project_id=? AND id=?`,
		domain.NotFound, c.Name, c.Description, optionalTime(c.ArchivedAt), c.ProjectID, c.ID)
}

func (r repository) ScopeBusy(s domain.Scope) (bool, error) {
	const scope = `project_id=?1 AND (?2='' OR channel_id=?2)`
	return readOne(r, func(row scanner) (busy bool, err error) {
		err = row.Scan(&busy)
		return
	}, `SELECT
		EXISTS(SELECT 1 FROM turns WHERE `+scope+` AND state IN `+activeRunStates+`)
		OR EXISTS(SELECT 1 FROM terminal_runs WHERE `+scope+` AND state IN `+activeRunStates+`)
		OR EXISTS(SELECT 1 FROM workspace_operations WHERE `+scope+` AND outcome IN ('pending','unknown','applied_sync_error'))
		OR EXISTS(SELECT 1 FROM sessions WHERE `+scope+` AND compaction_state='requested')
		OR EXISTS(SELECT 1 FROM audit_events a
			WHERE a.project_id=?1 AND (?2='' OR a.channel_id=?2)
			AND a.entity_type='worktree' AND a.event_type='worktree_application'
			AND json_extract(a.payload_json,'$.state')='confirmed' AND a.seq=(
				SELECT latest.seq FROM audit_events latest
				WHERE latest.entity_type=a.entity_type AND latest.entity_id=a.entity_id
				AND latest.project_id=a.project_id AND latest.channel_id=a.channel_id AND latest.event_type=a.event_type
				ORDER BY latest.seq DESC LIMIT 1))
		OR EXISTS(SELECT 1 FROM audit_events a
			WHERE a.project_id=?1 AND (?2='' OR a.channel_id=?2)
			AND a.entity_type='worktree' AND a.event_type='worktree_discard'
			AND json_extract(a.payload_json,'$.pending')=1 AND a.seq=(
				SELECT latest.seq FROM audit_events latest
				WHERE latest.entity_type=a.entity_type AND latest.entity_id=a.entity_id
				AND latest.project_id=a.project_id AND latest.channel_id=a.channel_id AND latest.event_type=a.event_type
				ORDER BY latest.seq DESC LIMIT 1))
		OR EXISTS(SELECT 1 FROM audit_events a JOIN idempotency_keys i ON a.entity_id=i.record_id
			WHERE a.project_id=?1 AND (?2='' OR a.channel_id=?2) AND a.entity_type='message_route'
			AND a.event_type='chat_route_reserved' AND i.operation='send_message' AND i.actor_id='user' AND i.result_json IS NULL)`, s.ProjectID, s.ChannelID)
}
