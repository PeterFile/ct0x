package store

import (
	"database/sql"
	"encoding/json"
	"errors"

	"agentworkspace/internal/domain"
)

func (r repository) NativeVerificationTree(scope domain.Scope, attemptID domain.ID) (domain.NativeVerificationTree, error) {
	var out domain.NativeVerificationTree
	err := r.readNativeVerificationAudit(scope, "worktree", attemptID, domain.NativeVerificationTreeEvent, &out)
	return out, err
}

func (r repository) NativeVerificationSubmission(scope domain.Scope, submissionID domain.ID) (domain.NativeVerificationTarget, error) {
	var out domain.NativeVerificationTarget
	err := r.readNativeVerificationAudit(scope, "submission", submissionID, domain.NativeVerificationSubmissionEvent, &out)
	return out, err
}

func (r repository) readNativeVerificationAudit(scope domain.Scope, entity string, id domain.ID, kind string, out any) error {
	var raw string
	err := r.tx.QueryRowContext(r.ctx, `SELECT payload_json->'data' FROM audit_events INDEXED BY idx_audit_events_entity
		WHERE entity_type=? AND entity_id=? AND project_id=? AND channel_id=? AND event_type=? AND actor_id=?
		ORDER BY seq DESC LIMIT 1`,
		entity, id, scope.ProjectID, scope.ChannelID, kind, domain.Platform).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.NotFound
	}
	if err != nil {
		return dbError(err)
	}
	return json.Unmarshal([]byte(raw), out)
}
