package store

import (
	"errors"

	"agentworkspace/internal/domain"
)

func (r repository) LatestContextWindow(session domain.Session) (*domain.ContextWindowObservation, error) {
	observation, err := readOne(r, func(row scanner) (window *domain.ContextWindowObservation, err error) {
		err = row.Scan(jsonInto(&window))
		return
	}, `SELECT CASE WHEN state='succeeded' AND receipt_json<>'' AND receipt_json->>'native_session_id'=?
		THEN receipt_json->'context_window' END
		FROM turns WHERE project_id=? AND channel_id=? AND session_id=? AND member_id=? AND task_id IS ?
		AND accepted_at IS NOT NULL ORDER BY created_at DESC, id DESC LIMIT 1`, session.NativeSessionID,
		session.ProjectID, session.ChannelID, session.ID, session.MemberID, nullZero(session.TaskID))
	if errors.Is(err, domain.NotFound) {
		return nil, nil
	}
	return observation, err
}

func (r repository) SessionCompactions(scope domain.Scope, sessionID domain.ID, q domain.PageQuery) (domain.Page[domain.CompactionRecord], error) {
	return readPage(r, func(row scanner) (c domain.CompactionRecord, err error) {
		err = row.Scan(&c.RequestID, when(&c.RequestedAt), &c.Trigger, &c.Mode, &c.State, maybeWhen(&c.NativeFailedAt),
			maybeWhen(&c.FinishedAt), jsonInto(&c.Before), jsonInto(&c.FirstAfter))
		return
	}, q, func(c domain.CompactionRecord) []string { return timeKey(c.RequestedAt, c.RequestID) },
		`WITH history AS (
			SELECT payload_json->>'request_id' AS request_id,
				MIN(seq) FILTER (WHERE event_type='session_compaction_requested') AS request_seq,
				MAX(seq) FILTER (WHERE event_type='session_compaction_result') AS result_seq,
				MAX(seq) FILTER (WHERE event_type='native_compaction_failed') AS failure_seq,
				MIN(seq) FILTER (WHERE event_type='session_compaction_observed') AS first_sample_seq
			FROM audit_events INDEXED BY idx_audit_events_entity
			WHERE entity_type='session' AND entity_id=? AND project_id=? AND channel_id=? AND actor_id=?
				AND event_type IN ('session_compaction_requested','session_compaction_result','native_compaction_failed','session_compaction_observed')
			GROUP BY request_id
		) SELECT h.request_id,req.created_at,COALESCE(req.payload_json->>'trigger',''),
			COALESCE(res.payload_json->>'mode',''),COALESCE(res.payload_json->>'state','requested'),
			failure.created_at,CASE WHEN res.payload_json->>'state'<>'requested' THEN res.created_at END,
			req.payload_json->'before',sample.payload_json->'first_after'
		FROM history h JOIN audit_events req ON req.seq=h.request_seq
			LEFT JOIN audit_events res ON res.seq=h.result_seq
			LEFT JOIN audit_events failure ON failure.seq=h.failure_seq
			LEFT JOIN audit_events sample ON sample.seq=h.first_sample_seq
		WHERE h.request_id<>''`, "req.created_at, h.request_id", sessionID, scope.ProjectID, scope.ChannelID, domain.Platform)
}
