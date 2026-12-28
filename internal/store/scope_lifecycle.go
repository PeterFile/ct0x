package store

import (
	"agentworkspace/internal/domain"
)

func (r repository) SaveProjectMetadata(p domain.Project) error {
	return r.change(`UPDATE projects SET name=?, description=?, archived_at=? WHERE workspace_id=? AND id=?`,
		domain.NotFound, p.Name, p.Description, optionalTime(p.ArchivedAt), defaultWorkspaceID, p.ID)
}

func (r repository) SaveChannelMetadata(c domain.Channel) error {
	return r.change(`UPDATE channels SET name=?, description=?, archived_at=?, default_chat_member_id=? WHERE project_id=? AND id=?`,
		domain.NotFound, channelLookupName(c), c.Description, optionalTime(c.ArchivedAt), nullZero(c.DefaultChatMemberID), c.ProjectID, c.ID)
}

func (r repository) ScopeBusy(s domain.Scope) (bool, error) {
	const scope = `project_id=?1 AND (?2='' OR channel_id=?2)`
	return readOne(r, func(row scanner) (busy bool, err error) {
		err = row.Scan(&busy)
		return
	}, `SELECT
		EXISTS(SELECT 1 FROM turns WHERE `+scope+` AND state IN `+activeRunStates+`)
		OR EXISTS(SELECT 1 FROM direct_turns t JOIN direct_chats c ON c.id=t.chat_id
			WHERE ?2='' AND c.project_id=?1 AND (t.state='queued' OR t.state IN `+activeRunStates+`))
		OR EXISTS(SELECT 1 FROM terminal_runs WHERE `+scope+` AND state IN `+activeRunStates+`)
		OR EXISTS(SELECT 1 FROM worktree_syncs WHERE `+scope+` AND status='pending' AND worktree_state='active')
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
		OR EXISTS(SELECT 1 FROM message_steers WHERE `+scope+` AND state IN ('pending','sending','unknown'))`, s.ProjectID, s.ChannelID)
}
