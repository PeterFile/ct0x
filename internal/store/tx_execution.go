package store

import (
	"errors"
	"slices"
	"strconv"
	"time"

	"agentworkspace/internal/domain"
)

const sessionSelect = `SELECT id,project_id,channel_id,COALESCE(task_id,''),generation,member_id,provider_id,binding_json,native_session_id,
	COALESCE(resumed_from_session_id,''),delivered_through_sequence,context_revision,COALESCE(native_ref_json->'$.bot_roster',''),compaction_state,
	COALESCE(compacted_through_sequence,0),COALESCE(compacted_through_message_id,''),COALESCE(compaction_summary_json,''),compaction_requested_at,
	compaction_completed_at,compaction_error,created_at,updated_at,archived_at FROM sessions WHERE project_id=? AND channel_id=?`

func scanSession(s scanner) (x domain.Session, err error) {
	err = s.Scan(&x.ID, &x.ProjectID, &x.ChannelID, &x.TaskID, &x.Generation, &x.MemberID, &x.ProviderID, jsonInto(&x.Route), &x.NativeSessionID, &x.ResumedFromID,
		&x.DeliveredThroughSequence, &x.ContextRevision, &x.BotRosterJSON, &x.CompactionState, &x.CompactedThroughSequence, &x.CompactedThroughMessageID,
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

func (r repository) RecordSessionBotRoster(id domain.ID, roster string) error {
	return r.change(`UPDATE sessions SET native_ref_json=json_set(COALESCE(native_ref_json,'{}'),'$.bot_roster',json(?))
		WHERE id=? AND (native_ref_json IS NULL OR json_type(native_ref_json)='object')`, domain.PreconditionFailed, roster, id)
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
	return r.change(`INSERT INTO sessions(id,project_id,channel_id,task_id,generation,member_id,provider_id,binding_json,native_session_id,
		resumed_from_session_id,delivered_through_sequence,context_revision,compaction_state,compacted_through_sequence,
		compacted_through_message_id,compaction_summary_json,compaction_requested_at,compaction_completed_at,compaction_error,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET
		native_session_id=excluded.native_session_id,delivered_through_sequence=excluded.delivered_through_sequence,
		context_revision=excluded.context_revision,compaction_state=excluded.compaction_state,
		compacted_through_sequence=excluded.compacted_through_sequence,compacted_through_message_id=excluded.compacted_through_message_id,
		compaction_summary_json=excluded.compaction_summary_json,
		compaction_requested_at=excluded.compaction_requested_at,compaction_completed_at=excluded.compaction_completed_at,
		compaction_error=excluded.compaction_error,updated_at=excluded.updated_at WHERE project_id=excluded.project_id
		AND channel_id=excluded.channel_id AND task_id IS excluded.task_id AND member_id=excluded.member_id AND generation=excluded.generation
		AND excluded.delivered_through_sequence>=delivered_through_sequence
		AND COALESCE(excluded.compacted_through_sequence,0)>=COALESCE(compacted_through_sequence,0)`,
		domain.PreconditionFailed, s.ID, s.ProjectID, s.ChannelID, nullZero(s.TaskID), s.Generation, s.MemberID, s.ProviderID, asJSON(s.Route), s.NativeSessionID, nullZero(s.ResumedFromID),
		s.DeliveredThroughSequence, s.ContextRevision, s.CompactionState, nullZero(s.CompactedThroughSequence), nullZero(s.CompactedThroughMessageID),
		nullZero(s.CompactionSummaryJSON), optionalTime(s.CompactionRequestedAt), optionalTime(s.CompactionCompletedAt),
		s.CompactionError, stamp(s.CreatedAt), stamp(s.UpdatedAt))
}

func (r repository) MarkInterruptedCompactions(at time.Time, reason string) error {
	return r.exec(`UPDATE sessions SET compaction_error=?,updated_at=? WHERE compaction_state=? AND compaction_error=''`,
		reason, stamp(at), domain.CompactionRequested)
}

const activeRunStates = `('starting','running','cancel_requested','unknown')`

const confirmedExit = `(SELECT e.created_at FROM audit_events e INDEXED BY idx_audit_events_entity
	WHERE e.entity_type='turn' AND e.entity_id=t.id AND e.project_id=t.project_id AND e.channel_id=t.channel_id
	AND e.actor_id='platform' AND e.event_type='process_exit_verified' ORDER BY e.seq LIMIT 1)`

const turnSelect = `SELECT id,project_id,channel_id,COALESCE(task_id,''),context_through,COALESCE(session_id,''),member_id,delivery_id,wakeup_id,
	claim_token,state,external_pid,external_pgid,external_process_started_at,external_boot_id,native_session_id,receipt_json,reason,
	reply_message_id,accepted_at,cancel_requested_at,created_at,updated_at,
	CASE WHEN t.state IN ('unknown','failed_reconciled','aborted_after_crash') THEN ` + confirmedExit + ` END FROM turns t`

func scanTurn(s scanner) (t domain.Turn, err error) {
	err = s.Scan(&t.ID, &t.ProjectID, &t.ChannelID, &t.TaskID, &t.ContextThrough, &t.SessionID, &t.MemberID, &t.DeliveryID, &t.WakeupID, &t.ClaimToken, &t.State,
		&t.Process.PID, &t.Process.PGID, &t.Process.StartedAt, &t.Process.BootID, &t.AcceptedNativeID, jsonInto(&t.Receipt), &t.Reason, &t.ReplyMessageID,
		maybeWhen(&t.AcceptedAt), maybeWhen(&t.CancelRequestedAt), when(&t.CreatedAt), when(&t.UpdatedAt), maybeWhen(&t.ProcessExitedAt))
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

func (r repository) HasRetiredExecution(scope domain.Scope, turnID domain.ID) (bool, error) {
	var retired bool
	err := r.tx.QueryRowContext(r.ctx, `SELECT EXISTS(
		SELECT 1 FROM audit_events INDEXED BY idx_audit_events_entity
		WHERE entity_type='turn' AND entity_id=?1 AND project_id=?2 AND channel_id=?3 AND actor_id=?4
		AND event_type IN ('darwin_verification_record','native_verification_command')
	) OR EXISTS(
		SELECT 1 FROM turns t JOIN turn_wakeups tw ON tw.turn_id=t.id JOIN wakeups w ON w.id=tw.wakeup_id
		WHERE t.id=?1 AND t.project_id=?2 AND t.channel_id=?3
		AND (w.reason GLOB 'verification:*' OR json_type(NULLIF(t.receipt_json,''),'$.darwin_verification') IS NOT NULL)
	)`, turnID, scope.ProjectID, scope.ChannelID, domain.Platform).Scan(&retired)
	return retired, dbError(err)
}

func (r repository) InsertTurn(t domain.Turn) error {
	receipt := ""
	if t.Receipt != nil {
		receipt = asJSON(t.Receipt)
	}
	return r.exec(`INSERT INTO turns(id,project_id,channel_id,task_id,context_through,session_id,member_id,delivery_id,wakeup_id,claim_token,
		state,external_pid,external_pgid,external_process_started_at,external_boot_id,native_session_id,receipt_json,reason,reply_message_id,accepted_at,
		cancel_requested_at,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, t.ID, t.ProjectID, t.ChannelID, nullZero(t.TaskID), t.ContextThrough, nullZero(t.SessionID), t.MemberID,
		t.DeliveryID, t.WakeupID, t.ClaimToken, t.State, t.Process.PID, t.Process.PGID, t.Process.StartedAt, t.Process.BootID, t.AcceptedNativeID, receipt,
		t.Reason, t.ReplyMessageID, optionalTime(t.AcceptedAt), optionalTime(t.CancelRequestedAt), stamp(t.CreatedAt), stamp(t.UpdatedAt))
}

func (r repository) UpdateTurn(t domain.Turn, expectedClaimToken string) error {
	receipt := ""
	if t.Receipt != nil {
		receipt = asJSON(t.Receipt)
	}
	if err := r.change(`UPDATE turns SET session_id=?,claim_token=?,state=?,external_pid=?,external_pgid=?,
		external_process_started_at=?,external_boot_id=?,native_session_id=COALESCE(NULLIF(native_session_id,''),?),receipt_json=COALESCE(NULLIF(receipt_json,''),?),reason=?,
		reply_message_id=?,accepted_at=COALESCE(accepted_at,?),cancel_requested_at=COALESCE(cancel_requested_at,?),updated_at=?
		WHERE id=? AND claim_token=? AND project_id=? AND channel_id=? AND task_id IS ? AND member_id=?
		AND state IN `+activeRunStates+` AND (receipt_json='' OR ?='' OR receipt_json=?)
		AND (state<>'unknown' OR ? IN ('unknown','failed_reconciled','aborted_after_crash'))
		AND (state<>'cancel_requested' OR ? NOT IN ('starting','running'))
		AND (state<>'running' OR ?<>'starting')
		AND (?='' OR EXISTS(SELECT 1 FROM messages m WHERE m.project_id=turns.project_id AND m.channel_id=turns.channel_id
		AND m.id=?))`, domain.PreconditionFailed, nullZero(t.SessionID), t.ClaimToken, t.State,
		t.Process.PID, t.Process.PGID, t.Process.StartedAt, t.Process.BootID, t.AcceptedNativeID, receipt, t.Reason, t.ReplyMessageID, optionalTime(t.AcceptedAt),
		optionalTime(t.CancelRequestedAt), stamp(t.UpdatedAt), t.ID, expectedClaimToken, t.ProjectID, t.ChannelID, nullZero(t.TaskID), t.MemberID,
		receipt, receipt, t.State, t.State, t.State, t.ReplyMessageID, t.ReplyMessageID); err != nil {
		return err
	}
	return r.finishBudget(t)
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
	run.WorkspaceAccess, err = r.runWorkingDirectory(run)
	if err != nil {
		return run, err
	}
	run.HasChanges, err = readOne(r, scanBool, `SELECT EXISTS(SELECT 1`+visibleChanges+`
		WHERE x.turn_id=? AND x.project_id=? AND x.channel_id=? AND t.member_id=?)`, t.ID, t.ProjectID, t.ChannelID, t.MemberID)
	return run, err
}

func (r repository) runWorkingDirectory(run domain.AgentRun) (string, error) {
	if run.AcceptedAt == nil && (run.Receipt == nil || run.Receipt.AcceptedAt == nil) {
		return "未确认", nil
	}
	if run.Attempt != nil && run.Attempt.Worktree != nil {
		return "独立 Git 工作树", nil
	}
	roots, err := r.TurnExecutionRoots(run.ID)
	if err != nil {
		return "", err
	}
	if len(roots) == 2 && run.TaskID == "" {
		roots = slices.DeleteFunc(roots, func(root domain.TurnExecutionRoot) bool { return root.SourceRootID == "" })
	}
	if len(roots) == 1 && roots[0].SourceRootID == run.ProjectID {
		if run.TaskID == "" {
			project, err := r.Project(run.ProjectID)
			if err != nil {
				return "", err
			}
			if roots[0].ResourceKey != project.RootResourceKey && roots[0].ResolvedRoot != project.RootPath {
				return "独立项目副本", nil
			}
		}
		return "项目原目录", nil
	}
	if len(roots) == 0 {
		project, err := r.Project(run.ProjectID)
		if err != nil {
			return "", err
		}
		if project.RootPath == "" {
			return "项目托管工作区", nil
		}
		if run.TaskID == "" || run.Attempt != nil {
			return "会话目录", nil
		}
	}
	return "未确认", nil
}

const runAuditScope = `a.entity_type='turn' AND a.entity_id=? AND a.project_id=? AND a.channel_id=? AND a.actor_id=?`

func (r repository) TurnPassedToPeer(turn domain.Turn) (bool, error) {
	return readOne(r, scanBool, `SELECT EXISTS(SELECT 1 FROM audit_events a INDEXED BY idx_audit_events_entity
		WHERE `+runAuditScope+` AND a.event_type IN ('question_forwarded','discussion_relayed'))`,
		turn.ID, turn.ProjectID, turn.ChannelID, turn.MemberID)
}

func (r repository) RunPublishedMessage(turn domain.Turn, message domain.ID) (bool, error) {
	return readOne(r, scanBool, `SELECT EXISTS(SELECT 1 FROM audit_events a WHERE `+runAuditScope+`
		AND a.event_type='run_message' AND json_extract(a.payload_json,'$.message_id')=?)`,
		turn.ID, turn.ProjectID, turn.ChannelID, turn.MemberID, message)
}

func (r repository) AgentRunActivity(id domain.ID, q domain.PageQuery) (domain.RunActivity, error) {
	t, err := r.Turn(id)
	if err != nil {
		return domain.RunActivity{}, err
	}
	return r.runActivity(t, q)
}

func (r repository) runActivity(t domain.Turn, q domain.PageQuery) (domain.RunActivity, error) {
	page, err := readPage(r, scanMessage, q, func(m domain.Message) []string {
		return []string{strconv.FormatInt(m.Sequence, 10)}
	}, messageSelect+` JOIN audit_events a INDEXED BY idx_audit_events_entity
		ON a.project_id=m.project_id AND a.channel_id=m.channel_id AND a.actor_id=m.sender_id
		AND json_extract(a.payload_json,'$.message_id')=m.id
		WHERE `+runAuditScope+` AND a.event_type='run_message' AND m.source_kind='member'`, "m.sequence", t.ID, t.ProjectID, t.ChannelID, t.MemberID)
	return domain.RunActivity{Messages: page.Items, NextCursor: page.NextCursor}, err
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
	if t.Receipt != nil {
		run.ElapsedMS = runElapsedMS(t.State, t.CreatedAt, t.Receipt.FinishedAt)
	}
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
	if !trigger.Background || trigger.TaskID != "" {
		run.Trigger = &trigger
	}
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
	return run, err
}

func (r repository) InsertExplanation(s domain.Scope, member domain.ID, key string, explanation domain.RunExplanation) error {
	return r.change(`INSERT INTO run_explanations(turn_id,project_id,channel_id,member_id,idempotency_key,text,created_at)
		SELECT id,project_id,channel_id,member_id,?,?,? FROM turns
		WHERE id=? AND project_id=? AND channel_id=? AND member_id=?`, domain.NotFound,
		key, explanation.Text, stamp(explanation.CreatedAt), explanation.TurnID, s.ProjectID, s.ChannelID, member)
}
