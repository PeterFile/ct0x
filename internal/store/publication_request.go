package store

import "agentworkspace/internal/domain"

const publicationRequestSchema = `
CREATE TABLE IF NOT EXISTS worktree_publication_requests (
	message_id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL,
	channel_id TEXT NOT NULL,
	task_id TEXT,
	state TEXT NOT NULL CHECK (state IN ('waiting','ready','settled')),
	version INTEGER NOT NULL CHECK (version>0),
	record_json TEXT NOT NULL CHECK (json_valid(record_json)),
	FOREIGN KEY(message_id,project_id,channel_id) REFERENCES messages(id,project_id,channel_id) ON DELETE CASCADE,
	FOREIGN KEY(task_id,project_id,channel_id) REFERENCES tasks(id,project_id,channel_id) ON DELETE CASCADE
) STRICT;
CREATE UNIQUE INDEX IF NOT EXISTS idx_active_publication_request
	ON worktree_publication_requests(project_id,channel_id,task_id) WHERE state<>'settled';
CREATE INDEX IF NOT EXISTS idx_ready_publication_request
	ON worktree_publication_requests(state) WHERE state='ready';`

func scanPublicationRequest(row scanner) (p domain.PublicationRequest, err error) {
	var record struct {
		domain.PublicationRequest
		Target *domain.PublicationTarget
	}
	if err := row.Scan(jsonInto(&record)); err != nil {
		return p, err
	}
	p = record.PublicationRequest
	if record.Target != nil {
		if p.Selected || p.Targets != nil {
			return p, domain.Invalid
		}
		p.Targets = []domain.PublicationTarget{*record.Target}
	}
	return p, nil
}

func (r repository) PublicationRequest(s domain.Scope, message domain.ID) (domain.PublicationRequest, error) {
	return readOne(r, scanPublicationRequest, `SELECT record_json FROM worktree_publication_requests
		WHERE project_id=? AND channel_id=? AND message_id=?`, s.ProjectID, s.ChannelID, message)
}

func (r repository) ActivePublicationRequest(s domain.Scope, task domain.ID) (domain.PublicationRequest, error) {
	return readOne(r, scanPublicationRequest, `SELECT record_json FROM worktree_publication_requests
		WHERE project_id=? AND channel_id=? AND task_id=? AND state<>'settled'`, s.ProjectID, s.ChannelID, task)
}

func (r repository) ReadyPublicationRequests(after domain.ID) ([]domain.PublicationRequest, error) {
	return readList(r, scanPublicationRequest, `SELECT record_json FROM worktree_publication_requests
		WHERE state='ready' AND message_id>? ORDER BY message_id LIMIT 32`, after)
}

func (r repository) SavePublicationRequest(p domain.PublicationRequest) error {
	if p.Version == 1 {
		return r.change(`INSERT INTO worktree_publication_requests
			(message_id,project_id,channel_id,task_id,state,version,record_json)
			SELECT id,project_id,channel_id,?,?,1,? FROM messages
			WHERE id=? AND project_id=? AND channel_id=? AND sender_id=? AND source_kind=? ON CONFLICT DO NOTHING`,
			domain.Conflict, nullZero(p.TaskID), p.State, asJSON(p), p.SourceMessageID, p.ProjectID, p.ChannelID, domain.LocalUser, domain.SourceUser)
	}
	return r.change(`UPDATE worktree_publication_requests SET task_id=?,state=?,version=?,record_json=?
		WHERE message_id=? AND project_id=? AND channel_id=? AND version=? AND state<>'settled'
		AND (task_id IS NULL OR task_id=?)`, domain.Conflict, nullZero(p.TaskID), p.State, p.Version, asJSON(p),
		p.SourceMessageID, p.ProjectID, p.ChannelID, p.Version-1, p.TaskID)
}

func (r repository) PublicationWorkInput(p domain.PublicationRequest) (domain.WorkInput, error) {
	return readOne(r, func(row scanner) (w domain.WorkInput, err error) {
		err = row.Scan(&w.Content, &w.Constraint)
		return
	}, `SELECT content,after_constraint FROM task_work_inputs
		WHERE source_id=? AND source_id=source_message_id AND project_id=? AND channel_id=?
		AND task_id=? AND task_revision=? AND mandate_id=? AND assignment_id=?
		AND consumed_turn_id=? AND status='consumed'`, p.SourceMessageID, p.ProjectID, p.ChannelID, p.TaskID, p.TaskRevision, p.MandateID, p.AssignmentID, p.InputTurnID)
}

func (r repository) PublicationTreeChanged(project, tree domain.ID, revision string) (bool, error) {
	return readOne(r, scanBool, `SELECT payload_json->>'changed' FROM audit_events INDEXED BY idx_audit_events_entity
        WHERE entity_type='worktree' AND entity_id=? AND project_id=? AND event_type='worktree_seal'
        AND payload_json->>'revision'=? AND json_type(payload_json,'$.changed') IN ('true','false')
        ORDER BY seq DESC LIMIT 1`, tree, project, revision)
}
