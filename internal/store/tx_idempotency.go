package store

import (
	"database/sql"
	"encoding/json"
	"errors"

	"agentworkspace/internal/domain"
)

func (r repository) ReserveIdempotency(x domain.IdempotencyRecord) (*domain.IdempotencyRecord, error) {
	result, err := r.tx.ExecContext(r.ctx, `INSERT INTO idempotency_keys(operation,actor_id,scope_id,idempotency_key,payload_sha256,
		record_id,created_at) VALUES(?,?,?,?,?,?,?) ON CONFLICT(operation,actor_id,scope_id,idempotency_key) DO NOTHING`,
		x.Operation, x.ActorID, x.ScopeID, x.Key, x.PayloadSHA256, x.RecordID, stamp(x.CreatedAt))
	if err != nil {
		return nil, dbError(err)
	}
	n, err := result.RowsAffected()
	if err != nil || n != 0 {
		return nil, dbError(err)
	}
	return r.Idempotency(x)
}

func (r repository) Idempotency(x domain.IdempotencyRecord) (*domain.IdempotencyRecord, error) {
	prior := x
	var raw string
	var erased bool
	err := r.tx.QueryRowContext(r.ctx, `SELECT payload_sha256,record_id,COALESCE(result_json,''),created_at,erased_by IS NOT NULL
		FROM idempotency_keys WHERE operation=? AND actor_id=? AND scope_id=? AND idempotency_key=?`,
		x.Operation, x.ActorID, x.ScopeID, x.Key).Scan(&prior.PayloadSHA256, &prior.RecordID, &raw, when(&prior.CreatedAt), &erased)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, dbError(err)
	}
	if prior.PayloadSHA256 != x.PayloadSHA256 {
		return nil, domain.Problem{Code: domain.Conflict, Message: "幂等键对应的请求内容冲突"}
	}
	if erased {
		return nil, domain.Problem{Code: domain.NotFound, Message: "该请求的原始结果已随项目或频道永久删除"}
	}
	prior.Result = nil
	if raw != "" {
		prior.Result = []byte(raw)
	}
	return &prior, nil
}

func (r repository) CompleteIdempotency(x domain.IdempotencyRecord) error {
	return r.change(`UPDATE idempotency_keys SET result_json=?,record_id=?
		WHERE operation=? AND actor_id=? AND scope_id=? AND idempotency_key=?
		AND payload_sha256=? AND result_json IS NULL AND erased_by IS NULL`,
		domain.PreconditionFailed, string(x.Result), x.RecordID, x.Operation, x.ActorID, x.ScopeID, x.Key, x.PayloadSHA256)
}

func (r repository) InsertAudit(a domain.AuditEvent) error {
	return r.exec(`INSERT INTO audit_events(id,project_id,channel_id,actor_id,event_type,entity_type,entity_id,payload_json,created_at)
		VALUES(?,?,?,?,?,?,?,?,?)`, a.ID, nullZero(a.ProjectID), nullZero(a.ChannelID), a.ActorID, a.Type, a.EntityType, a.EntityID,
		string(a.Payload), stamp(a.CreatedAt))
}

func (r repository) WorktreeApplication(projectID, attemptID domain.ID) (domain.WorktreeApplication, error) {
	var result domain.WorktreeApplication
	var raw string
	err := r.tx.QueryRowContext(r.ctx, `SELECT payload_json FROM audit_events INDEXED BY idx_audit_events_entity
		WHERE entity_type='worktree' AND entity_id=? AND project_id=? AND event_type='worktree_application'
		ORDER BY seq DESC LIMIT 1`, attemptID, projectID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return result, domain.NotFound
	}
	if err != nil {
		return result, dbError(err)
	}
	err = json.Unmarshal([]byte(raw), &result)
	return result, err
}

func (r repository) WorktreeDiscard(projectID, attemptID domain.ID) (domain.WorktreeDiscardRecord, error) {
	var result domain.WorktreeDiscardRecord
	var raw string
	err := r.tx.QueryRowContext(r.ctx, `SELECT payload_json FROM audit_events INDEXED BY idx_audit_events_entity
		WHERE entity_type='worktree' AND entity_id=? AND project_id=? AND event_type='worktree_discard'
		ORDER BY seq DESC LIMIT 1`, attemptID, projectID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return result, domain.NotFound
	}
	if err != nil {
		return result, dbError(err)
	}
	return result, json.Unmarshal([]byte(raw), &result)
}

func (r repository) NativeWorkerRecord(scope domain.Scope, turnID domain.ID) (domain.NativeWorkerRecord, error) {
	var lease domain.NativeWorkerRecord
	var raw string
	err := r.tx.QueryRowContext(r.ctx, `SELECT payload_json FROM audit_events INDEXED BY idx_audit_events_entity
		WHERE entity_type='turn' AND entity_id=? AND project_id=? AND channel_id=? AND event_type='native_worker_armed'
		ORDER BY seq DESC LIMIT 1`, turnID, scope.ProjectID, scope.ChannelID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return lease, domain.NotFound
	}
	if err != nil {
		return lease, dbError(err)
	}
	err = json.Unmarshal([]byte(raw), &lease)
	return lease, err
}

func (r repository) WorktreeVolumeRecord(projectID, attemptID domain.ID) (domain.WorktreeVolumeRecord, error) {
	var record domain.WorktreeVolumeRecord
	var raw string
	err := r.tx.QueryRowContext(r.ctx, `SELECT payload_json FROM audit_events INDEXED BY idx_audit_events_entity
		WHERE entity_type='worktree' AND entity_id=? AND project_id=? AND event_type='worktree_volume'
		ORDER BY seq DESC LIMIT 1`, attemptID, projectID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return record, domain.NotFound
	}
	if err != nil {
		return record, dbError(err)
	}
	return record, json.Unmarshal([]byte(raw), &record)
}

func (r repository) WorktreeVolumeSubmission(scope domain.Scope, attemptID domain.ID) (domain.WorktreeVolumeSubmission, error) {
	var submission domain.WorktreeVolumeSubmission
	var raw string
	err := r.tx.QueryRowContext(r.ctx, `SELECT payload_json FROM audit_events INDEXED BY idx_audit_events_entity
		WHERE entity_type='worktree' AND entity_id=? AND project_id=? AND channel_id=? AND event_type='worktree_volume_submission'
		ORDER BY seq DESC LIMIT 1`, attemptID, scope.ProjectID, scope.ChannelID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return submission, domain.NotFound
	}
	if err != nil {
		return submission, dbError(err)
	}
	return submission, json.Unmarshal([]byte(raw), &submission)
}

func (r repository) WorktreeRevision(projectID, attemptID domain.ID) (string, error) {
	return r.auditRevision(projectID, attemptID, "worktree", "worktree_seal")
}

func (r repository) SubmissionWorktreeRevision(projectID, submissionID domain.ID) (string, error) {
	return r.auditRevision(projectID, submissionID, "submission", "submission_worktree")
}

func (r repository) auditRevision(projectID, entityID domain.ID, entityType, eventType string) (string, error) {
	var revision string
	err := r.tx.QueryRowContext(r.ctx, `SELECT json_extract(payload_json, '$.revision') FROM audit_events INDEXED BY idx_audit_events_entity
		WHERE entity_type=? AND entity_id=? AND project_id=? AND event_type=?
		ORDER BY seq DESC LIMIT 1`, entityType, entityID, projectID, eventType).Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return revision, dbError(err)
}

func (r repository) MessageRouteEvents(scope domain.Scope, id domain.ID) ([]domain.AuditEvent, error) {
	return r.scopedAuditEvents(scope, "message_route", id)
}

func (r repository) InvestigationEvents(scope domain.Scope, id domain.ID) ([]domain.AuditEvent, error) {
	return r.scopedAuditEvents(scope, "investigation_evaluation", id)
}

func (r repository) CompactionProcessEvents(scope domain.Scope, id domain.ID) ([]domain.AuditEvent, error) {
	return r.scopedAuditEvents(scope, "compaction_process", id)
}

func (r repository) scopedAuditEvents(scope domain.Scope, entity string, id domain.ID) ([]domain.AuditEvent, error) {
	return readList(r, func(row scanner) (a domain.AuditEvent, err error) {
		a.Scope = domain.Scope{ProjectID: scope.ProjectID, ChannelID: scope.ChannelID}
		a.EntityType, a.EntityID = entity, id
		var raw string
		err = row.Scan(&a.ID, &a.Type, &a.ActorID, &raw, when(&a.CreatedAt))
		a.Payload = json.RawMessage(raw)
		return
	}, `SELECT id,event_type,actor_id,payload_json,created_at
        FROM audit_events INDEXED BY idx_audit_events_entity
        WHERE entity_type=? AND entity_id=? AND project_id=? AND channel_id=?
        ORDER BY seq LIMIT 5`, entity, id, scope.ProjectID, scope.ChannelID)
}

func (r repository) PendingMessageRoutes(scope domain.Scope, limit int) ([]domain.PendingMessageRoute, error) {
	query := `SELECT a.project_id,a.channel_id,i.operation,i.actor_id,i.scope_id,i.idempotency_key,
        i.payload_sha256,i.record_id,i.created_at FROM idempotency_keys i
        JOIN audit_events a INDEXED BY idx_audit_events_entity ON a.entity_type='message_route'
            AND a.entity_id=i.record_id AND a.event_type='chat_route_reserved'
        WHERE i.operation='send_message' AND i.actor_id='user' AND i.result_json IS NULL`
	args := []any{}
	if scope.ChannelID != "" {
		query += " AND a.project_id=? AND a.channel_id=?"
		args = append(args, scope.ProjectID, scope.ChannelID)
	}
	return readList(r, func(row scanner) (p domain.PendingMessageRoute, err error) {
		x := &p.Record
		err = row.Scan(&p.ProjectID, &p.ChannelID, &x.Operation, &x.ActorID, &x.ScopeID, &x.Key,
			&x.PayloadSHA256, &x.RecordID, when(&x.CreatedAt))
		return
	}, query+` ORDER BY a.seq LIMIT ?`, append(args, limit)...)
}

func (r repository) MessageRouteCorrectionRevision(scope domain.Scope, id domain.ID) (int64, error) {
	return readOne(r, func(row scanner) (revision int64, err error) {
		err = row.Scan(&revision)
		return
	}, `SELECT COALESCE(MAX(sequence),0) FROM thread_corrections
        WHERE project_id=? AND channel_id=? AND target_message_id=? AND previous_thread_id<>effective_thread_id`,
		scope.ProjectID, scope.ChannelID, id)
}

func (r repository) MessageRouteGrantGeneration(scope domain.Scope) ([2]int64, error) {
	return readOne(r, func(row scanner) (generation [2]int64, err error) {
		err = row.Scan(&generation[0], &generation[1])
		return
	}, `SELECT COUNT(*),COUNT(*) FILTER (WHERE status='revoked') FROM workspace_grants
        WHERE project_id=? AND channel_id=?`, scope.ProjectID, scope.ChannelID)
}

func (r repository) WorkInputDirectoryLimit(scope domain.Scope, id domain.ID) (domain.WorkDirectoryLimit, error) {
	return readOne(r, func(row scanner) (limit domain.WorkDirectoryLimit, err error) {
		err = row.Scan(&limit)
		return
	}, `SELECT payload_json->>'directory_limit' FROM audit_events INDEXED BY idx_audit_events_entity
        WHERE entity_type='message' AND entity_id=? AND project_id=? AND channel_id=?
          AND event_type='work_input_directory_limit' AND actor_id=?
        ORDER BY seq DESC LIMIT 1`, id, scope.ProjectID, scope.ChannelID, domain.Platform)
}
