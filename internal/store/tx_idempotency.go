package store

import (
	"database/sql"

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
	err := r.tx.QueryRowContext(r.ctx, `SELECT payload_sha256,record_id,COALESCE(result_json,''),created_at
		FROM idempotency_keys WHERE operation=? AND actor_id=? AND scope_id=? AND idempotency_key=?`,
		x.Operation, x.ActorID, x.ScopeID, x.Key).Scan(&prior.PayloadSHA256, &prior.RecordID, &raw, when(&prior.CreatedAt))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, dbError(err)
	}
	if prior.PayloadSHA256 != x.PayloadSHA256 {
		return nil, domain.Problem{Code: domain.Conflict, Message: "幂等键对应的请求内容冲突"}
	}
	prior.Result = nil
	if raw != "" {
		prior.Result = []byte(raw)
	}
	return &prior, nil
}

func (r repository) CompleteIdempotency(x domain.IdempotencyRecord) error {
	return r.change(`UPDATE idempotency_keys SET result_json=?,record_id=?
		WHERE operation=? AND actor_id=? AND scope_id=? AND idempotency_key=? AND payload_sha256=? AND result_json IS NULL`,
		domain.PreconditionFailed, string(x.Result), x.RecordID, x.Operation, x.ActorID, x.ScopeID, x.Key, x.PayloadSHA256)
}

func (r repository) InsertAudit(a domain.AuditEvent) error {
	return r.exec(`INSERT INTO audit_events(id,project_id,channel_id,actor_id,event_type,entity_type,entity_id,payload_json,created_at)
		VALUES(?,?,?,?,?,?,?,?,?)`, a.ID, nullZero(a.ProjectID), nullZero(a.ChannelID), a.ActorID, a.Type, a.EntityType, a.EntityID,
		string(a.Payload), stamp(a.CreatedAt))
}
