package store

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

const sessionSelect = `SELECT id,project_id,channel_id,COALESCE(task_id,''),generation,member_id,provider_id,native_session_id,
	COALESCE(resumed_from_session_id,''),delivered_through_sequence,context_revision,compaction_state,
	COALESCE(compacted_through_sequence,0),COALESCE(compacted_through_message_id,''),COALESCE(compaction_summary_json,''),compaction_requested_at,
	compaction_completed_at,compaction_error,created_at,updated_at,archived_at FROM sessions WHERE project_id=? AND channel_id=?`

func scanSession(s scanner) (x domain.Session, err error) {
	err = s.Scan(&x.ID, &x.ProjectID, &x.ChannelID, &x.TaskID, &x.Generation, &x.MemberID, &x.ProviderID, &x.NativeSessionID, &x.ResumedFromID,
		&x.DeliveredThroughSequence, &x.ContextRevision, &x.CompactionState, &x.CompactedThroughSequence, &x.CompactedThroughMessageID,
		&x.CompactionSummaryJSON, maybeWhen(&x.CompactionRequestedAt), maybeWhen(&x.CompactionCompletedAt),
		&x.CompactionError, when(&x.CreatedAt), when(&x.UpdatedAt), maybeWhen(&x.ArchivedAt))
	return
}

func (r repository) Sessions(s domain.Scope, q domain.PageQuery) (domain.Page[domain.Session], error) {
	return readPage(r, scanSession, q, func(x domain.Session) []string { return []string{string(x.ID)} }, sessionSelect, "id", s.ProjectID, s.ChannelID)
}

func (r repository) Session(s domain.Scope, id domain.ID) (domain.Session, error) {
	return readOne(r, scanSession, sessionSelect+` AND id=?`, s.ProjectID, s.ChannelID, id)
}

func (r repository) MemberSession(s domain.Scope, member, task domain.ID) (domain.Session, error) {
	return readOne(r, scanSession, sessionSelect+` AND member_id=? AND task_id IS ? ORDER BY generation DESC LIMIT 1`,
		s.ProjectID, s.ChannelID, member, nullZero(task))
}

func (r repository) SaveSession(s domain.Session) error {
	if s.Generation == 0 {
		err := r.tx.QueryRowContext(r.ctx, `SELECT COALESCE(
			(SELECT generation FROM sessions WHERE id=?),
			(SELECT MAX(generation)+1 FROM sessions WHERE project_id=? AND channel_id=? AND member_id=? AND task_id IS ?),1)`,
			s.ID, s.ProjectID, s.ChannelID, s.MemberID, nullZero(s.TaskID)).Scan(&s.Generation)
		if err != nil {
			return dbError(err)
		}
	}
	return r.change(`INSERT INTO sessions(id,project_id,channel_id,task_id,generation,member_id,provider_id,native_session_id,
		resumed_from_session_id,delivered_through_sequence,context_revision,compaction_state,compacted_through_sequence,
		compacted_through_message_id,compaction_summary_json,compaction_requested_at,compaction_completed_at,compaction_error,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET
		native_session_id=excluded.native_session_id,delivered_through_sequence=excluded.delivered_through_sequence,
		context_revision=excluded.context_revision,compaction_state=excluded.compaction_state,
		compacted_through_sequence=excluded.compacted_through_sequence,compacted_through_message_id=excluded.compacted_through_message_id,
		compaction_summary_json=excluded.compaction_summary_json,
		compaction_requested_at=excluded.compaction_requested_at,compaction_completed_at=excluded.compaction_completed_at,
		compaction_error=excluded.compaction_error,updated_at=excluded.updated_at WHERE project_id=excluded.project_id
		AND channel_id=excluded.channel_id AND task_id IS excluded.task_id AND member_id=excluded.member_id AND generation=excluded.generation
		AND excluded.delivered_through_sequence>=delivered_through_sequence
		AND COALESCE(excluded.compacted_through_sequence,0)>=COALESCE(compacted_through_sequence,0)`,
		domain.PreconditionFailed, s.ID, s.ProjectID, s.ChannelID, nullZero(s.TaskID), s.Generation, s.MemberID, s.ProviderID, s.NativeSessionID, nullZero(s.ResumedFromID),
		s.DeliveredThroughSequence, s.ContextRevision, s.CompactionState, nullZero(s.CompactedThroughSequence), nullZero(s.CompactedThroughMessageID),
		nullZero(s.CompactionSummaryJSON), optionalTime(s.CompactionRequestedAt), optionalTime(s.CompactionCompletedAt),
		s.CompactionError, stamp(s.CreatedAt), stamp(s.UpdatedAt))
}

func (r repository) MarkInterruptedCompactions(at time.Time, reason string) error {
	return r.exec(`UPDATE sessions SET compaction_error=?,updated_at=? WHERE compaction_state=? AND compaction_error=''`,
		reason, stamp(at), domain.CompactionRequested)
}

const activeRunStates = `('starting','running','cancel_requested','unknown')`

const turnSelect = `SELECT id,project_id,channel_id,COALESCE(task_id,''),context_through,COALESCE(session_id,''),member_id,delivery_id,wakeup_id,
	claim_token,state,external_pid,external_pgid,external_process_started_at,external_boot_id,receipt_json,reason,
	reply_message_id,accepted_at,cancel_requested_at,created_at,updated_at FROM turns`

func scanTurn(s scanner) (t domain.Turn, err error) {
	err = s.Scan(&t.ID, &t.ProjectID, &t.ChannelID, &t.TaskID, &t.ContextThrough, &t.SessionID, &t.MemberID, &t.DeliveryID, &t.WakeupID, &t.ClaimToken, &t.State,
		&t.Process.PID, &t.Process.PGID, &t.Process.StartedAt, &t.Process.BootID, jsonInto(&t.Receipt), &t.Reason, &t.ReplyMessageID,
		maybeWhen(&t.AcceptedAt), maybeWhen(&t.CancelRequestedAt), when(&t.CreatedAt), when(&t.UpdatedAt))
	return
}

func (r repository) Turn(id domain.ID) (domain.Turn, error) {
	return readOne(r, scanTurn, turnSelect+` WHERE id=?`, id)
}

func (r repository) LastDeliveryTurn(s domain.Scope, delivery domain.ID) (domain.Turn, error) {
	return readOne(r, scanTurn, turnSelect+` WHERE project_id=? AND channel_id=?
		AND id IN (SELECT tw.turn_id FROM turn_wakeups tw JOIN wakeups w ON w.id=tw.wakeup_id WHERE w.delivery_id=?)
		ORDER BY created_at DESC,id DESC LIMIT 1`, s.ProjectID, s.ChannelID, delivery)
}

func (r repository) ActiveTurns() ([]domain.Turn, error) {
	return readList(r, scanTurn, turnSelect+` WHERE state IN `+activeRunStates+` ORDER BY state,member_id,id`)
}

func (r repository) InsertTurn(t domain.Turn) error {
	receipt := ""
	if t.Receipt != nil {
		receipt = asJSON(t.Receipt)
	}
	return r.exec(`INSERT INTO turns(id,project_id,channel_id,task_id,context_through,session_id,member_id,delivery_id,wakeup_id,claim_token,
		state,external_pid,external_pgid,external_process_started_at,external_boot_id,receipt_json,reason,reply_message_id,accepted_at,
		cancel_requested_at,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, t.ID, t.ProjectID, t.ChannelID, nullZero(t.TaskID), t.ContextThrough, nullZero(t.SessionID), t.MemberID,
		t.DeliveryID, t.WakeupID, t.ClaimToken, t.State, t.Process.PID, t.Process.PGID, t.Process.StartedAt, t.Process.BootID, receipt,
		t.Reason, t.ReplyMessageID, optionalTime(t.AcceptedAt), optionalTime(t.CancelRequestedAt), stamp(t.CreatedAt), stamp(t.UpdatedAt))
}

func (r repository) UpdateTurn(t domain.Turn, expectedClaimToken string) error {
	receipt := ""
	if t.Receipt != nil {
		receipt = asJSON(t.Receipt)
	}
	return r.change(`UPDATE turns SET session_id=?,claim_token=?,state=?,external_pid=?,external_pgid=?,
		external_process_started_at=?,external_boot_id=?,receipt_json=COALESCE(NULLIF(receipt_json,''),?),reason=?,
		reply_message_id=?,accepted_at=COALESCE(accepted_at,?),cancel_requested_at=COALESCE(cancel_requested_at,?),updated_at=?
		WHERE id=? AND claim_token=? AND project_id=? AND channel_id=? AND task_id IS ? AND member_id=?
		AND state IN `+activeRunStates+` AND (receipt_json='' OR ?='' OR receipt_json=?)
		AND (state<>'unknown' OR ? IN ('unknown','failed_reconciled','aborted_after_crash'))
		AND (state<>'cancel_requested' OR ? NOT IN ('starting','running'))
		AND (state<>'running' OR ?<>'starting')
		AND (?='' OR EXISTS(SELECT 1 FROM messages m WHERE m.project_id=turns.project_id AND m.channel_id=turns.channel_id
		AND m.id=?))`, domain.PreconditionFailed, nullZero(t.SessionID), t.ClaimToken, t.State,
		t.Process.PID, t.Process.PGID, t.Process.StartedAt, t.Process.BootID, receipt, t.Reason, t.ReplyMessageID, optionalTime(t.AcceptedAt),
		optionalTime(t.CancelRequestedAt), stamp(t.UpdatedAt), t.ID, expectedClaimToken, t.ProjectID, t.ChannelID, nullZero(t.TaskID), t.MemberID,
		receipt, receipt, t.State, t.State, t.State, t.ReplyMessageID, t.ReplyMessageID)
}

func (r repository) AgentRun(id domain.ID) (domain.AgentRun, error) {
	t, err := r.Turn(id)
	if err != nil {
		return domain.AgentRun{}, err
	}
	run, err := r.runDetails(t)
	if err != nil {
		return run, err
	}
	if run.Attempt != nil {
		run.Submission, err = r.runSubmission(t, run.Attempt.ID)
		if err != nil {
			return run, err
		}
	}
	run.RunActivity, err = r.runActivity(t, domain.PageQuery{Limit: maxLimit})
	if err != nil {
		return run, err
	}
	if t.State == domain.RunFailedReconciled || t.State == domain.RunAbortedAfterCrash {
		rec, recErr := readOne(r, func(row scanner) (out domain.RunReconciliation, err error) {
			var payload struct {
				Process domain.ProcessIdentity `json:"process"`
				Mode    domain.ReconcileMode   `json:"mode"`
			}
			err = row.Scan(&out.AuditID, jsonInto(&payload), when(&out.CreatedAt))
			out.Process, out.Mode = payload.Process, payload.Mode
			return
		}, `SELECT id,payload_json,created_at FROM audit_events INDEXED BY idx_audit_events_entity
			WHERE entity_type='turn' AND entity_id=? AND event_type='execution_reconciled'
			AND project_id=? AND channel_id=? ORDER BY seq DESC LIMIT 1`,
			t.ID, t.ProjectID, t.ChannelID)
		if recErr == nil {
			run.Reconciliation = &rec
		} else if !errors.Is(recErr, domain.NotFound) {
			return run, recErr
		}
	}
	run.WorkspaceAccess, err = r.runWorkspaceAccess(run)
	return run, err
}

func (r repository) runWorkspaceAccess(run domain.AgentRun) (string, error) {
	if run.TaskID == "" {
		return "聊天使用私有工作区，无项目文件访问权限。", nil
	}
	if run.Attempt != nil && run.Attempt.Worktree != nil {
		return "任务使用独立工作树，合回前不修改原项目。", nil
	}
	record, err := r.NativeWorkerRecord(run.Scope, run.ID)
	if errors.Is(err, domain.NotFound) {
		return "本轮未记录原生工作区，文件工具按任务权限单独核验。", nil
	}
	if err != nil {
		return "", err
	}
	if slices.ContainsFunc(record.Scope.Roots, func(root domain.NativeExecutionRoot) bool { return root.Writable }) {
		return "本轮原生执行按任务授权读写，写入范围由物理目录锁限定。", nil
	}
	return "本轮原生执行只读，命令和文件工具均不能修改项目。", nil
}

func (r repository) runSubmission(t domain.Turn, attempt domain.ID) (*domain.RunSubmission, error) {
	var source domain.ID
	submission, err := readOne(r, func(row scanner) (out domain.RunSubmission, err error) {
		err = row.Scan(&out.SubmissionID, &source)
		return
	}, `SELECT s.id,d.source_message_id FROM submissions s JOIN decisions d
		ON s.id=d.question_json->>'submission_id' AND s.task_id=d.task_id AND s.task_revision=d.task_revision
		AND s.project_id=d.project_id AND s.channel_id=d.channel_id
		WHERE s.attempt_id=? AND s.project_id=? AND s.channel_id=? AND s.task_id=? AND s.submitted_by=?
		AND d.recipient_id='user' AND d.question_json->>'action'='review_submission'`,
		attempt, t.ProjectID, t.ChannelID, t.TaskID, t.MemberID)
	if errors.Is(err, domain.NotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	receipts, err := r.SubmissionReceipts(t.Scope, []domain.ID{source})
	if err != nil {
		return nil, err
	}
	for _, receipt := range receipts {
		if receipt.SubmissionID == submission.SubmissionID {
			submission.Verifications = receipt.Verifications
			if receipt.AnswerReview != nil {
				submission.Review = receipt.AnswerReview.Outcome
			}
			break
		}
	}
	return &submission, nil
}

const runAuditScope = `a.entity_type='turn' AND a.entity_id=? AND a.project_id=? AND a.channel_id=? AND a.actor_id=?`

func (r repository) RunPublishedMessage(turn domain.Turn, message domain.ID) (bool, error) {
	return readOne(r, scanBool, `SELECT EXISTS(SELECT 1 FROM audit_events a WHERE `+runAuditScope+`
		AND a.event_type='run_message' AND json_extract(a.payload_json,'$.message_id')=?)`,
		turn.ID, turn.ProjectID, turn.ChannelID, turn.MemberID, message)
}

func (r repository) ArtifactReadCompleted(id domain.ExecutionIdentity, ref domain.ArtifactRef, hash string, size int64) (bool, error) {
	return readOne(r, func(row scanner) (complete bool, err error) {
		err = row.Scan(&complete)
		return
	}, `WITH reads AS (
		SELECT a.event_type,a.payload_json
		FROM audit_events a INDEXED BY idx_audit_events_entity
		WHERE `+runAuditScope+` AND a.event_type IN ('artifact_read','artifact_read_chunk')
		AND a.payload_json->>'artifact_id'=? AND a.payload_json->>'version_id'=?
	), ranges AS (
		SELECT CASE WHEN json_type(payload_json,'$.start')='integer' THEN payload_json->>'start' END AS chunk_start,
			CASE WHEN json_type(payload_json,'$.end')='integer' THEN payload_json->>'end' END AS chunk_end
		FROM reads
		WHERE event_type='artifact_read_chunk' AND payload_json->>'blob_hash'=?
		AND NOT EXISTS (SELECT 1 FROM reads WHERE event_type='artifact_read')
	), coverage AS (
		SELECT chunk_start,chunk_end,COALESCE(MAX(chunk_end) OVER (
			ORDER BY chunk_start,chunk_end ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING
		),0) AS prior_end
		FROM ranges
	)
		SELECT COALESCE(MAX(chunk_end)=? AND COUNT(*) FILTER (
			WHERE typeof(chunk_start)<>'integer' OR typeof(chunk_end)<>'integer'
			OR chunk_start<0 OR chunk_end<chunk_start OR chunk_start>prior_end
		)=0,0)
		FROM coverage`, id.TurnID, id.ProjectID, id.ChannelID, id.MemberID, ref.ArtifactID, ref.VersionID, hash, size)
}

func (r repository) SubmissionArtifactReadSequence(t domain.Turn, submission domain.ID) (int64, error) {
	return readOne(r, func(row scanner) (seq int64, err error) {
		err = row.Scan(&seq)
		return
	}, `WITH reads AS (
		SELECT a.payload_json->>'artifact_id' AS artifact_id,a.payload_json->>'version_id' AS version_id,MIN(a.seq) AS first_seq
		FROM audit_events a INDEXED BY idx_audit_events_entity
		WHERE `+runAuditScope+` AND a.event_type='artifact_read' GROUP BY 1,2
	)
		SELECT COALESCE(CASE WHEN COUNT(*)=COUNT(r.first_seq) THEN MAX(r.first_seq) END,0)
		FROM submission_artifacts s LEFT JOIN reads r ON r.artifact_id=s.artifact_id AND r.version_id=s.version_id
		WHERE s.submission_id=?`, t.ID, t.ProjectID, t.ChannelID, t.MemberID, submission)
}

func (r repository) AgentRunActivity(id domain.ID, q domain.PageQuery) (domain.RunActivity, error) {
	t, err := r.Turn(id)
	if err != nil {
		return domain.RunActivity{}, err
	}
	return r.runActivity(t, q)
}

func (r repository) runActivity(t domain.Turn, q domain.PageQuery) (domain.RunActivity, error) {
	verification, verdictSequence, err := r.runVerification(t)
	if err != nil {
		return domain.RunActivity{}, err
	}
	type auditEntry struct {
		seq  int64
		kind string
	}
	args := []any{t.ID, t.ProjectID, t.ChannelID, t.MemberID}
	page, err := readPage(r, func(row scanner) (entry auditEntry, err error) {
		err = row.Scan(&entry.seq, &entry.kind)
		return
	}, q, func(entry auditEntry) []string { return []string{strconv.FormatInt(entry.seq, 10)} },
		`SELECT a.seq,a.event_type FROM audit_events a INDEXED BY idx_audit_events_entity WHERE `+runAuditScope+
			` AND a.event_type IN ('run_message','artifact_read','workspace_read')`, "a.seq", args...)
	out := domain.RunActivity{NextCursor: page.NextCursor, Verification: verification}
	if err != nil || len(page.Items) == 0 {
		return out, err
	}
	window := append(args, page.Items[len(page.Items)-1].seq, page.Items[0].seq)
	if slices.ContainsFunc(page.Items, func(entry auditEntry) bool { return entry.kind == "run_message" }) {
		out.Messages, err = readList(r, scanMessage, messageSelect+` JOIN audit_events a INDEXED BY idx_audit_events_entity
			ON a.project_id=m.project_id AND a.channel_id=m.channel_id AND a.actor_id=m.sender_id
			AND json_extract(a.payload_json,'$.message_id')=m.id
			WHERE `+runAuditScope+` AND a.event_type='run_message' AND a.seq BETWEEN ? AND ?
			AND m.source_kind='member' ORDER BY a.seq DESC`, window...)
		if err != nil {
			return out, err
		}
	}
	if slices.ContainsFunc(page.Items, func(entry auditEntry) bool { return entry.kind == "artifact_read" }) {
		var proofSequence int64
		var proofArtifacts map[domain.ArtifactRef]bool
		if verification != nil && verification.Outcome == domain.VerificationPassed && verification.ArtifactReadSequence > 0 {
			proofSequence = verification.ArtifactReadSequence
			proofArtifacts = make(map[domain.ArtifactRef]bool, len(verification.Artifacts))
			for _, ref := range verification.Artifacts {
				proofArtifacts[ref] = true
			}
		}
		out.ArtifactReads, err = readList(r, func(row scanner) (read domain.ArtifactRead, err error) {
			var seq int64
			err = row.Scan(jsonInto(&read.ArtifactRef), &read.ID, when(&read.CreatedAt), &seq)
			read.SupportsVerdict = seq <= proofSequence && proofArtifacts[read.ArtifactRef]
			if verdictSequence > 0 {
				read.VerdictPosition = domain.BeforeVerdict
				if seq > verdictSequence {
					read.VerdictPosition = domain.AfterVerdict
				}
			}
			return
		}, `SELECT a.payload_json,a.id,a.created_at,a.seq FROM audit_events a INDEXED BY idx_audit_events_entity
			WHERE `+runAuditScope+` AND a.event_type='artifact_read' AND a.seq BETWEEN ? AND ? ORDER BY a.seq DESC`, window...)
		if err != nil {
			return out, err
		}
	}
	if slices.ContainsFunc(page.Items, func(entry auditEntry) bool { return entry.kind == "workspace_read" }) {
		out.Reads, err = readList(r, func(row scanner) (read domain.WorkspaceRead, err error) {
			err = row.Scan(jsonInto(&read), &read.ID, when(&read.CreatedAt))
			return
		}, `SELECT a.payload_json,a.id,a.created_at FROM audit_events a INDEXED BY idx_audit_events_entity
			WHERE `+runAuditScope+` AND a.event_type='workspace_read' AND a.seq BETWEEN ? AND ? ORDER BY a.seq DESC`, window...)
	}
	return out, err
}

func (r repository) runVerification(t domain.Turn) (*domain.Verification, int64, error) {
	wake, err := r.Wakeup(t.WakeupID)
	if err != nil {
		return nil, 0, err
	}
	request, verifying := strings.CutPrefix(wake.Reason, domain.VerifierWakeupPrefix)
	if !verifying {
		return nil, 0, nil
	}
	var seq int64
	verdict, err := readOne(r, func(row scanner) (out domain.Verification, err error) {
		err = scanVerificationColumns(row, &out, &seq)
		return
	}, verificationColumns+`,COALESCE((SELECT a.seq FROM audit_events a
		WHERE a.id=v.id AND `+runAuditScope+` AND a.event_type=?),0)`+verificationTables+verificationScope+
		` AND v.task_id=? AND v.verifier_id=? AND v.outcome<>'pending'
		AND v.evidence_json->>'request_id'=? AND v.evidence_json->>'turn_id'=?`,
		t.ID, t.ProjectID, t.ChannelID, t.MemberID, domain.VerificationRecordedEvent,
		t.ProjectID, t.ChannelID, wake.TaskID, t.MemberID, request, t.ID)
	if errors.Is(err, domain.NotFound) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	return &verdict, seq, nil
}

func (r repository) AgentRuns(s domain.Scope, member domain.ID, q domain.PageQuery) (domain.Page[domain.AgentRun], error) {
	query, args := optionalFilter(turnSelect+` WHERE 1=1`, "project_id", s.ProjectID, nil)
	query, args = optionalFilter(query, "channel_id", s.ChannelID, args)
	query, args = optionalFilter(query, "member_id", member, args)
	turns, err := readPage(r, scanTurn, q, func(t domain.Turn) []string { return timeKey(t.CreatedAt, t.ID) }, query, "created_at, id", args...)
	if err != nil {
		return domain.Page[domain.AgentRun]{}, err
	}
	page := domain.Page[domain.AgentRun]{Items: make([]domain.AgentRun, 0, len(turns.Items)), NextCursor: turns.NextCursor}
	for _, turn := range turns.Items {
		run, err := r.runDetails(turn)
		if err != nil {
			return domain.Page[domain.AgentRun]{}, err
		}
		page.Items = append(page.Items, run)
	}
	return page, nil
}

func (r repository) runDetails(t domain.Turn) (domain.AgentRun, error) {
	run := domain.AgentRun{Turn: t, Trust: domain.TrustedLocal}
	if t.Receipt != nil && t.Receipt.Provider != nil && t.Receipt.Provider.Selection.Bound() &&
		t.Receipt.Provider.Trust.Sandboxed() {
		run.Trust = t.Receipt.Provider.Trust
	}
	attempt, err := r.TurnAttempt(t.ID)
	if err == nil {
		run.Attempt = &attempt
	} else if !errors.Is(err, domain.NotFound) {
		return run, err
	}
	delivery, err := r.Delivery(t.Scope, t.DeliveryID)
	if err != nil {
		return run, err
	}
	channel := domain.Scope{ProjectID: t.ProjectID, ChannelID: t.ChannelID}
	trigger, err := r.Message(channel, delivery.MessageID)
	if err != nil {
		return run, err
	}
	run.Trigger = &trigger
	if t.ReplyMessageID != "" {
		reply, err := r.Message(channel, t.ReplyMessageID)
		if err != nil {
			return run, err
		}
		run.Reply = &reply
	}
	if err := r.tx.QueryRowContext(r.ctx, `SELECT m.name,COALESCE(e.text,''),e.created_at FROM channel_members m
		LEFT JOIN run_explanations e ON e.turn_id=? AND e.project_id=m.project_id
		AND e.channel_id=m.channel_id AND e.member_id=m.id
		WHERE m.project_id=? AND m.channel_id=? AND m.id=?`,
		t.ID, t.ProjectID, t.ChannelID, t.MemberID).Scan(&run.MemberName, &run.PublicExplanation, maybeWhen(&run.PublicExplanationAt)); err != nil {
		return run, dbError(err)
	}
	run.Skills, err = r.TurnSkills(t.ID)
	if err != nil {
		return run, err
	}
	run.Operations, err = r.Operations(t.ID)
	return run, err
}

func (r repository) InsertExplanation(s domain.Scope, member domain.ID, key string, explanation domain.RunExplanation) error {
	return r.change(`INSERT INTO run_explanations(turn_id,project_id,channel_id,member_id,idempotency_key,text,created_at)
		SELECT id,project_id,channel_id,member_id,?,?,? FROM turns
		WHERE id=? AND project_id=? AND channel_id=? AND member_id=?`, domain.NotFound,
		key, explanation.Text, stamp(explanation.CreatedAt), explanation.TurnID, s.ProjectID, s.ChannelID, member)
}
