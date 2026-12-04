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

func (r repository) NativeVerificationTarget(scope domain.Scope, requestID domain.ID) (domain.NativeVerificationTarget, error) {
	var out domain.NativeVerificationTarget
	err := r.readNativeVerificationAudit(scope, "verification", requestID, domain.NativeVerificationTargetEvent, &out)
	return out, err
}

func (r repository) NativeVerificationSubmission(scope domain.Scope, submissionID domain.ID) (domain.NativeVerificationTarget, error) {
	var out domain.NativeVerificationTarget
	err := r.readNativeVerificationAudit(scope, "submission", submissionID, domain.NativeVerificationSubmissionEvent, &out)
	return out, err
}

func (r repository) DarwinVerificationRecord(scope domain.Scope, turnID domain.ID) (domain.DarwinVerificationRecord, error) {
	var out domain.DarwinVerificationRecord
	err := r.readNativeVerificationAudit(scope, "turn", turnID, domain.DarwinVerificationRecordEvent, &out)
	return out, err
}

func (r repository) readNativeVerificationAudit(scope domain.Scope, entity string, id domain.ID, kind string, out any) error {
	var raw string
	err := r.tx.QueryRowContext(r.ctx, `SELECT payload_json->'data' FROM audit_events INDEXED BY idx_audit_events_entity
		WHERE entity_type=? AND entity_id=? AND project_id=? AND channel_id=? AND event_type=? AND actor_id=?
		AND payload_json->>'thread_id'=? ORDER BY seq DESC LIMIT 1`,
		entity, id, scope.ProjectID, scope.ChannelID, kind, domain.Platform, scope.ThreadID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.NotFound
	}
	if err != nil {
		return dbError(err)
	}
	return json.Unmarshal([]byte(raw), out)
}

func (r repository) SuccessfulNativeVerificationCommand(scope domain.Scope, turnID, requestID domain.ID) (bool, error) {
	var exists bool
	err := r.tx.QueryRowContext(r.ctx, `SELECT EXISTS(SELECT 1 FROM audit_events INDEXED BY idx_audit_events_entity
		WHERE entity_type='turn' AND entity_id=? AND project_id=? AND channel_id=? AND event_type=? AND actor_id=?
		AND payload_json->>'thread_id'=? AND payload_json->>'request_id'=? AND payload_json->>'exit_code'=0)`,
		turnID, scope.ProjectID, scope.ChannelID, domain.NativeVerificationCommandEvent, domain.Platform, scope.ThreadID, requestID).Scan(&exists)
	return exists, dbError(err)
}
