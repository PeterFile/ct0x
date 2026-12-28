package store

import (
	"fmt"
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

const nativeAnswerProgress = `COALESCE(CASE WHEN d.status='answered' AND d.question_json->>'action'='native_reply' THEN (
		SELECT substr(e.event_type,length('native_reply_')+1) FROM audit_events e INDEXED BY idx_audit_events_entity
		WHERE e.entity_type='decision' AND e.entity_id=d.id AND e.actor_id='platform'
		AND e.project_id=d.project_id AND e.channel_id=d.channel_id
		AND e.payload_json->>'answer_id'=d.answer_id AND e.payload_json->>'turn_id'=d.author_turn_id
		AND e.event_type IN ('native_reply_sending','native_reply_received','native_reply_resumed')
		ORDER BY e.seq DESC LIMIT 1) END,'')`

const decisionColumns = `d.id,d.project_id,d.channel_id,p.name,c.name,COALESCE((SELECT subarea_id FROM messages WHERE id=d.source_message_id),''),
	CASE WHEN d.status<>'answered' THEN ''
		WHEN d.question_json->>'action'='native_reply' THEN 'saved'
		ELSE ` + answerProgress + ` END,
	COALESCE((SELECT cm.name FROM channel_members cm WHERE cm.id=d.author_member_id AND cm.project_id=d.project_id AND cm.channel_id=d.channel_id),''),COALESCE(d.task_id,''),
	COALESCE(d.task_revision,0),COALESCE(d.assignment_id,''),COALESCE(d.mandate_id,''),COALESCE(d.authority_generation,0),
	COALESCE(d.owner_member_id,''),d.kind,d.relay,d.status,d.source_message_id,d.author_member_id,COALESCE(d.author_turn_id,''),
	d.version,d.question_json,COALESCE(d.answer_id,''),COALESCE(d.answer_text,''),d.answer_option_index,COALESCE(d.answer_reply_message_id,''),
	d.created_at,d.expires_at,d.answered_at,d.withdrawn_at,
	` + nativeAnswerProgress + `,
	CASE WHEN d.status='answered' AND json_type(d.question_json,'$.items')='array' THEN (
		SELECT result_json->'answers' FROM idempotency_keys
		WHERE operation='record_decision_answer' AND actor_id='user' AND scope_id=d.id AND idempotency_key='answer'
	) END`

const decisionFrom = ` FROM decisions d
	JOIN projects p ON p.id=d.project_id JOIN channel_labels c ON c.id=d.channel_id AND c.project_id=d.project_id`

const decisionSelect = `SELECT ` + decisionColumns + `,NULL,'','',''` + decisionFrom

func scanDecision(row scanner) (d domain.Decision, err error) {
	err = row.Scan(&d.ID, &d.ProjectID, &d.ChannelID, &d.ProjectName, &d.ChannelName, &d.SubareaID, &d.AnswerProgress, &d.AuthorName, &d.TaskID, &d.TaskRevision, &d.AssignmentID,
		&d.MandateID, &d.AuthorityGeneration, &d.OwnerMemberID, &d.Kind, &d.Relay, &d.Status, &d.SourceMessageID, &d.AuthorMemberID,
		&d.AuthorTurnID, &d.Version, jsonInto(&d.Question), &d.AnswerID, &d.AnswerText, &d.AnswerOptionIndex, &d.AnswerMessageID,
		when(&d.CreatedAt), maybeWhen(&d.ExpiresAt), maybeWhen(&d.AnsweredAt), maybeWhen(&d.WithdrawnAt), &d.NativeReplyState, jsonInto(&d.Answers), jsonInto(&d.UnavailableOptionIndices),
		&d.DirectChatID, &d.DirectChatTitle, &d.BotID)
	switch d.NativeReplyState {
	case domain.NativeReceived:
		d.AnswerProgress = domain.AnswerReceived
	case domain.NativeResumed:
		d.AnswerProgress = domain.AnswerResumed
	}
	return
}

const decisionPolicyCurrent = `COALESCE(json_extract(d.question_json,'$.policy_revision'),0)=COALESCE((
	SELECT cp.revision FROM channel_policies cp WHERE cp.project_id=d.project_id AND cp.channel_id=d.channel_id
	AND ` + currentPolicy + `),0)`

const decisionTaskCurrent = `d.task_id IS NULL OR EXISTS(
	SELECT 1 FROM tasks t WHERE t.id=d.task_id AND t.project_id=d.project_id AND t.channel_id=d.channel_id
	AND t.revision=d.task_revision AND t.status NOT IN ('cancelled','completed')
	AND ((d.kind='handover' AND t.status IN ('open','handover_pending'))
		OR (d.kind<>'handover' AND t.status<>'handover_pending'))
	AND (d.mandate_id IS NULL OR EXISTS(SELECT 1 FROM mandates m WHERE m.id=d.mandate_id
		AND m.task_id=t.id AND m.authority_generation=d.authority_generation AND m.status='active'))
	AND (d.assignment_id IS NULL OR d.kind='handover' OR EXISTS(SELECT 1 FROM assignments a
		WHERE a.id=d.assignment_id AND a.task_id=t.id AND a.status='active')))`

const decisionMemberCurrent = `cm.project_id=d.project_id AND cm.channel_id=d.channel_id AND cm.status='active'`

const decisionOwnerCurrent = `d.owner_member_id IS NULL OR d.kind='handover'
	OR EXISTS(SELECT 1 FROM channel_members cm WHERE cm.id=d.owner_member_id AND ` + decisionMemberCurrent + `)`

const ordinaryDecisionGap = `d.kind='decision' AND d.relay='origin_channel' AND d.task_id IS NULL AND d.task_revision IS NULL
	AND d.assignment_id IS NULL AND d.mandate_id IS NULL AND d.authority_generation IS NULL
	AND d.owner_member_id IS NOT NULL AND d.author_turn_id IS NOT NULL AND COALESCE(d.question_json->>'action','')=''`

const appendDecisionVersion = `json_insert(version_history_json,'$[#]',
	json_object('version',version,'question',json(question_json),'owner_member_id',owner_member_id))`

const decisionSource = `SELECT 1 FROM messages source
	WHERE source.id=d.source_message_id AND source.project_id=d.project_id AND source.channel_id=d.channel_id`

const decisionSourceCurrent = `EXISTS(` + decisionSource + `)`

const pendingDecisionFilter = `d.recipient_id='user' AND d.status='open'
		AND p.archived_at IS NULL AND c.archived_at IS NULL AND (d.expires_at IS NULL OR d.expires_at>?)
		AND ` + decisionPolicyCurrent + ` AND (` + decisionTaskCurrent + `) AND (` + decisionOwnerCurrent + `)
		AND (` + decisionSourceCurrent + `)`

func (r repository) PendingDecisions(s domain.Scope, q domain.PageQuery) (domain.Page[domain.Decision], error) {
	query, args := decisionScope(decisionSelect+` WHERE `+pendingDecisionFilter, s)
	at := nowUTC()
	if s == (domain.Scope{}) {
		query = `SELECT * FROM (` + query + ` UNION ALL ` + directDecisionSelect + `
			AND d.status='open' AND h.chat_id IS NULL AND (d.expires_at IS NULL OR d.expires_at>?)) d WHERE 1`
		args = []any{defaultWorkspaceID, domain.LocalUser, at}
	}
	return readPage(r, scanDecision, q, func(d domain.Decision) []string { return timeKey(d.CreatedAt, d.ID) }, query, "d.created_at, d.id", append([]any{at}, args...)...)
}

func (r repository) DecisionReceipts(s domain.Scope, q domain.PageQuery) (domain.Page[domain.Decision], error) {
	query, args := decisionScope(decisionSelect+` WHERE d.recipient_id='user' AND d.status='answered'`, s)
	if s == (domain.Scope{}) {
		query = `SELECT * FROM (` + query + ` UNION ALL ` + directDecisionSelect + ` AND d.status='answered') d WHERE 1`
		args = []any{defaultWorkspaceID, domain.LocalUser}
	}
	return readPage(r, scanDecision, q, func(d domain.Decision) []string { return timeKey(*d.AnsweredAt, d.ID) }, query, "d.answered_at, d.id", args...)
}

func decisionScope(query string, s domain.Scope) (string, []any) {
	query, args := optionalFilter(query, "d.project_id", s.ProjectID, nil)
	query, args = optionalFilter(query, "d.channel_id", s.ChannelID, args)
	return query, args
}

func scanDecisionRef(row scanner) (d domain.DecisionRef, err error) {
	err = row.Scan(&d.ID, &d.ProjectID, &d.ChannelID)
	return
}

func (r repository) WithdrawStalePolicyDecisions(s domain.Scope, at time.Time) ([]domain.DecisionRef, error) {
	return readList(r, scanDecisionRef, `UPDATE decisions AS d SET status='withdrawn',withdrawn_at=?
		WHERE d.project_id=? AND d.channel_id=? AND d.status='open' AND NOT (`+decisionPolicyCurrent+`)
		RETURNING id,project_id,channel_id`, stamp(at), s.ProjectID, s.ChannelID)
}

func (r repository) WithdrawStaleTaskDecisions(s domain.Scope, task domain.ID, at time.Time) (bool, error) {
	return r.withdrawDecisions(`UPDATE decisions AS d SET status='withdrawn',withdrawn_at=?
		WHERE d.project_id=? AND d.channel_id=? AND d.task_id=? AND d.status='open' AND NOT (`+decisionTaskCurrent+`)`,
		stamp(at), s.ProjectID, s.ChannelID, task)
}

func (r repository) ReconcileMemberDecisions(s domain.Scope, member domain.ID, at time.Time) ([]domain.DecisionRef, error) {
	return readList(r, scanDecisionRef, `WITH stale AS MATERIALIZED (
		SELECT d.id AS decision_id, CASE WHEN (`+ordinaryDecisionGap+`) AND (`+decisionPolicyCurrent+`) THEN (
			SELECT report.member_id FROM decision_reporters report
			JOIN channel_members cm ON cm.id=report.member_id
			JOIN messages source ON source.id=report.source_message_id
			WHERE report.decision_id=d.id AND report.superseded_version IS NULL AND cm.task_id IS NULL AND `+decisionMemberCurrent+`
			ORDER BY source.sequence LIMIT 1
		) END AS replacement
		FROM decisions d WHERE d.project_id=? AND d.channel_id=? AND d.owner_member_id=? AND d.status='open'
		AND NOT (`+decisionOwnerCurrent+`)
	)
	UPDATE decisions SET owner_member_id=COALESCE(stale.replacement,owner_member_id),
		version=version+(stale.replacement IS NOT NULL),
		version_history_json=CASE WHEN stale.replacement IS NOT NULL THEN `+appendDecisionVersion+` ELSE version_history_json END,
		status=CASE WHEN stale.replacement IS NULL THEN 'withdrawn' ELSE status END,
		withdrawn_at=CASE WHEN stale.replacement IS NULL THEN ? END
	FROM stale WHERE id=stale.decision_id RETURNING id,project_id,channel_id`,
		s.ProjectID, s.ChannelID, member, stamp(at))
}

func (r repository) withdrawDecisions(query string, args ...any) (bool, error) {
	result, err := r.tx.ExecContext(r.ctx, query, args...)
	if err != nil {
		return false, dbError(err)
	}
	count, err := result.RowsAffected()
	return count != 0, dbError(err)
}

func (r repository) MatchingPendingDecision(d domain.Decision) (domain.Decision, error) {
	question := asJSON(d.Question)
	return readOne(r, scanDecision, decisionSelect+` WHERE d.recipient_id='user' AND d.status='open'
		AND d.project_id=? AND d.channel_id=? AND d.kind=? AND d.relay=?
		AND COALESCE(d.question_json->>'action','')<>'native_reply'
		AND d.task_id IS ? AND d.task_revision IS ? AND d.assignment_id IS ? AND d.mandate_id IS ?
		AND d.authority_generation IS ? AND d.expires_at IS ? AND (d.expires_at IS NULL OR d.expires_at>?)
		AND ((d.owner_member_id IS ? AND (d.question_json=? OR (? AND d.author_turn_id=?) OR (d.task_id IS NOT NULL AND d.kind<>'decision')))
			OR (? AND (`+ordinaryDecisionGap+`) AND (`+decisionOwnerCurrent+`) AND d.question_json=?))
		AND (SELECT subarea_id FROM messages WHERE id=d.source_message_id) IS ?
		AND d.question_json->>'text'=? AND COALESCE(d.question_json->>'policy_revision',0)=?
		ORDER BY (d.question_json=?) DESC,d.created_at DESC,d.id DESC LIMIT 1`, d.ProjectID, d.ChannelID, d.Kind, d.Relay,
		nullZero(d.TaskID), nullZero(d.TaskRevision), nullZero(d.AssignmentID), nullZero(d.MandateID),
		nullZero(d.AuthorityGeneration), optionalTime(d.ExpiresAt), nowUTC(), nullZero(d.OwnerMemberID), question, d.AuthorTurnID != "", nullZero(d.AuthorTurnID),
		d.OwnerMemberID != "" && d.AuthorTurnID != "", question,
		nullZero(d.SubareaID), d.Question.Text, d.Question.PolicyRevision, question)
}

func (r repository) CurrentDecisionReport(id, member domain.ID) (domain.DecisionReport, error) {
	return readOne(r, func(row scanner) (d domain.DecisionReport, err error) {
		err = row.Scan(&d.DecisionID, &d.DecisionVersion, &d.MemberID, &d.TurnID, &d.SourceMessageID)
		return
	}, `SELECT decision_id,decision_version,member_id,turn_id,source_message_id FROM decision_reporters
		WHERE decision_id=? AND member_id=? AND superseded_version IS NULL`, id, member)
}

func (r repository) InsertDecisionReport(report domain.DecisionReport) error {
	return r.change(`INSERT INTO decision_reporters(decision_id,decision_version,member_id,turn_id,source_message_id)
		SELECT d.id,d.version,source.sender_id,t.id,source.id FROM decisions d
		JOIN messages source ON source.id=? AND source.project_id=d.project_id AND source.channel_id=d.channel_id
			AND source.source_kind='member'
		JOIN turns t ON t.id=? AND t.project_id=d.project_id AND t.channel_id=d.channel_id
			AND t.member_id=source.sender_id
		WHERE d.id=? AND d.version=? AND d.status='open' AND (`+ordinaryDecisionGap+`)
		AND source.sender_id=? AND source.sender_id<>d.owner_member_id`, domain.PreconditionFailed,
		report.SourceMessageID, report.TurnID, report.DecisionID, report.DecisionVersion, report.MemberID)
}

func (r repository) Decision(id domain.ID) (domain.Decision, error) {
	return readOne(r, scanDecision, decisionSelect+` WHERE d.id=? AND d.recipient_id='user'`, id)
}

func (r repository) WithdrawNativeQuestions(at time.Time) error {
	if err := r.exec(`UPDATE direct_questions SET status='withdrawn',withdrawn_at=? WHERE status='open'`, stamp(at)); err != nil {
		return err
	}
	query := `UPDATE decisions SET status='withdrawn',withdrawn_at=?
		WHERE status='open' AND question_json->>'action'='native_reply'`
	return r.exec(query, stamp(at))
}

func (r repository) SaveDecision(d domain.Decision) error {
	var actor any
	if d.Status == domain.DecisionAnswered {
		actor = domain.LocalUser
	}
	return r.change(`INSERT INTO decisions(id,project_id,channel_id,task_id,task_revision,assignment_id,mandate_id,
		authority_generation,owner_member_id,kind,relay,recipient_id,status,source_message_id,author_member_id,author_turn_id,
		version,question_json,answer_id,answer_actor_id,answer_text,answer_option_index,answer_reply_message_id,created_at,expires_at,answered_at,withdrawn_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,'user',?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET version=excluded.version,question_json=excluded.question_json,status=excluded.status,
		version_history_json=CASE WHEN excluded.version>version THEN `+appendDecisionVersion+` ELSE version_history_json END,
		answer_id=excluded.answer_id,answer_actor_id=excluded.answer_actor_id,answer_text=excluded.answer_text,
		answer_option_index=excluded.answer_option_index,answer_reply_message_id=excluded.answer_reply_message_id,
		answered_at=excluded.answered_at,withdrawn_at=excluded.withdrawn_at
		WHERE project_id=excluded.project_id AND channel_id=excluded.channel_id AND status='open'
		AND ((excluded.status='open' AND excluded.version=version+1) OR (excluded.status<>'open' AND excluded.version=version))`,
		domain.Conflict, d.ID, d.ProjectID, d.ChannelID, nullZero(d.TaskID), nullZero(d.TaskRevision), nullZero(d.AssignmentID),
		nullZero(d.MandateID), nullZero(d.AuthorityGeneration), nullZero(d.OwnerMemberID), d.Kind, d.Relay, d.Status, d.SourceMessageID,
		d.AuthorMemberID, nullZero(d.AuthorTurnID), d.Version, asJSON(d.Question), nullZero(d.AnswerID), actor, nullZero(d.AnswerText),
		d.AnswerOptionIndex, nullZero(d.AnswerMessageID), stamp(d.CreatedAt), optionalTime(d.ExpiresAt), optionalTime(d.AnsweredAt), optionalTime(d.WithdrawnAt))
}

const waitingDelegation = `(SELECT event_type FROM audit_events WHERE entity_type='delegation_gate' AND entity_id=d.delivery_id
     AND project_id=d.project_id AND channel_id=d.channel_id ORDER BY seq DESC LIMIT 1)='` + domain.DelegationWaiting + `'`

const delegationStatus = `CASE WHEN EXISTS(SELECT 1 FROM task_work_reports
		WHERE delegation_id=d.id AND kind='delivered') THEN 'reported'
		WHEN EXISTS(SELECT 1 FROM wakeups w WHERE w.delivery_id=d.delivery_id AND w.state='suppressed')
		THEN 'suppressed' WHEN ` + waitingDelegation + ` THEN '` + domain.DelegationWaiting + `' ELSE 'active' END`

const delegationSelect = `SELECT d.id,d.project_id,d.channel_id,d.task_id,d.task_revision,d.assignment_id,d.mandate_id,
		d.authority_generation,d.owner_member_id,COALESCE(d.parent_delegation_id,''),d.delegator_member_id,d.depth,
		notice.sender_id,d.author_turn_id,COALESCE(d.author_attempt_id,''),d.member_id,d.question,
		COALESCE((SELECT payload_json FROM audit_events WHERE entity_type='delegation_gate' AND entity_id=d.delivery_id
			AND project_id=d.project_id AND channel_id=d.channel_id ORDER BY seq DESC LIMIT 1),'{}'),
		delivery.message_id,d.delivery_id,d.max_delegations,` + delegationStatus + `,d.created_at,
		COALESCE(t.state,''),COALESCE(t.id,''),
		COALESCE(NULLIF(t.reason,''),NULLIF(t.receipt_json,'')->>'reason',''),COALESCE(t.claim_token,''),
		COALESCE(w.state,''),COALESCE(r.id,''),
		CASE WHEN t.id IS NOT NULL THEN NULLIF(COALESCE(NULLIF(t.accepted_at,''),t.created_at),'') END,
		CASE WHEN t.id IS NOT NULL THEN COALESCE(
			NULLIF(NULLIF(t.receipt_json,'')->>'finished_at',''),
			CASE WHEN t.state IN ('not_started','succeeded','failed','aborted','truncated','failed_reconciled','aborted_after_crash')
				THEN NULLIF(t.updated_at,'') END
		) END,
		EXISTS(SELECT 1 FROM task_work_delegations child WHERE child.parent_delegation_id=d.id AND t.id IS NOT NULL AND child.author_turn_id=t.id)
		FROM task_work_delegations d
		JOIN deliveries delivery ON delivery.id=d.delivery_id
		JOIN messages notice ON notice.id=delivery.message_id
		LEFT JOIN wakeups w ON w.delivery_id=d.delivery_id
		LEFT JOIN turns t ON t.id=(
			SELECT t2.id FROM turns t2
			WHERE t2.project_id=d.project_id AND t2.channel_id=d.channel_id
				AND t2.task_id=d.task_id AND t2.member_id=d.member_id
				AND (t2.delivery_id=d.delivery_id OR t2.wakeup_id IN (
					SELECT w2.id FROM wakeups w2
					WHERE w2.project_id=d.project_id AND w2.channel_id=d.channel_id
						AND w2.task_id=d.task_id AND w2.member_id=d.member_id
						AND w2.reason='delegation_report:'||d.id
				))
			ORDER BY t2.created_at DESC, t2.id DESC LIMIT 1
		)
		LEFT JOIN task_work_reports r ON r.id=(
			SELECT r2.id FROM task_work_reports r2
			WHERE r2.delegation_id=d.id AND r2.kind='delivered'
			ORDER BY r2.ordinal DESC LIMIT 1
		)
		WHERE d.project_id=? AND d.channel_id=?`

func scanDelegation(row scanner) (d domain.WorkDelegation, err error) {
	var hasChild bool
	var claimToken string
	err = row.Scan(&d.ID, &d.ProjectID, &d.ChannelID, &d.TaskID, &d.TaskRevision, &d.AssignmentID, &d.MandateID,
		&d.AuthorityGeneration, &d.OwnerMemberID, &d.ParentDelegationID, &d.DelegatorMemberID, &d.Depth,
		&d.AuthorID, &d.AuthorTurnID, &d.AuthorAttemptID, &d.DelegateMemberID, &d.Question,
		jsonInto(&d.DelegationPrerequisites), &d.NoticeMessageID, &d.DeliveryID, &d.MaxDelegations, &d.Status, when(&d.CreatedAt),
		&d.ExecutionState, &d.TurnID, &d.ExecutionReason, &claimToken, &d.WakeupState, &d.ReportID,
		maybeWhen(&d.StartedAt), maybeWhen(&d.FinishedAt), &hasChild)
	if err != nil {
		return d, err
	}
	if claimToken != "" && strings.Contains(d.ExecutionReason, claimToken) {
		d.ExecutionReason = ""
	}
	deriveDelegationState(&d, hasChild)
	return d, nil
}

func deriveDelegationState(d *domain.WorkDelegation, hasChild bool) {
	if strings.ContainsAny(d.ExecutionReason, "/\\\r\n\x00") || len(d.ExecutionReason) > 512 {
		d.ExecutionReason = ""
	} else {
		d.ExecutionReason = publicHistory(d.ExecutionReason)
	}
	reasonOr := func(fallback string) string {
		if d.ExecutionReason != "" {
			return d.ExecutionReason
		}
		return fallback
	}
	switch {
	case d.Status == domain.DelegationWaiting:
		d.State, d.Notice = domain.DelegationWaiting, "等待依赖的工作交回"
	case d.RetryPending():
		d.State, d.Notice = "queued", "本轮尚未启动，已排队重试"
	case d.ExecutionState == domain.RunUnknown:
		d.State = "awaiting_reconciliation"
		d.NeedsAttention = true
		d.AttentionReason = reasonOr("委派执行结果待核对，确认前请勿重复执行")
	case d.ExecutionState == domain.RunStarting || d.ExecutionState == domain.RunRunning || d.ExecutionState == domain.RunCancelRequested:
		d.State = "running"
		if d.ExecutionState == domain.RunCancelRequested {
			d.NeedsAttention = true
			d.AttentionReason = reasonOr("委派执行正在取消中")
		}
	case d.ExecutionState != "" && d.ExecutionState != domain.RunSucceeded:
		d.State = "failed"
		d.NeedsAttention = true
		d.AttentionReason = reasonOr(fmt.Sprintf("委派执行未成功（%s）", d.ExecutionState))
	case d.ReportID != "" || d.Status == "reported":
		d.State = "reported"
	case d.Status == "suppressed" || d.WakeupState == domain.WakeupSuppressed:
		d.State = "suppressed"
		d.NeedsAttention = true
		d.AttentionReason = reasonOr("委派唤醒已被抑制，未执行")
		if d.DependencyFailure != "" {
			d.Notice, d.AttentionReason = d.DependencyFailure, d.DependencyFailure
		}
	case d.ExecutionState == domain.RunSucceeded:
		if hasChild {
			d.State = "waiting_for_children"
		} else {
			d.State = "missing_handback"
			d.NeedsAttention = true
			d.AttentionReason = reasonOr("委派执行已结束但未调用 handback_work 提交正式报告")
		}
	default:
		d.State = "queued"
	}
}

func (r repository) Delegation(s domain.Scope, id domain.ID) (domain.WorkDelegation, error) {
	query, args := delegationSelect+` AND d.id=?`, []any{s.ProjectID, s.ChannelID, id}
	return readOne(r, scanDelegation, query, args...)
}

func (r repository) Delegations(s domain.Scope, task domain.ID, q domain.PageQuery) (domain.Page[domain.WorkDelegation], error) {
	query, args := delegationSelect+` AND d.task_id=?`, []any{s.ProjectID, s.ChannelID, task}
	return readPage(r, scanDelegation, q, func(d domain.WorkDelegation) []string { return timeKey(d.CreatedAt, d.ID) }, query, "d.created_at, d.id", args...)
}

func (r repository) DelegationCount(s domain.Scope, task domain.ID) (int, error) {
	query, args := `SELECT COUNT(*) FROM task_work_delegations WHERE project_id=? AND channel_id=? AND task_id=?`, []any{s.ProjectID, s.ChannelID, task}
	return readOne(r, func(row scanner) (n int, err error) {
		err = row.Scan(&n)
		return
	}, query, args...)
}

func (r repository) ChildDelegationReports(s domain.Scope, parentDelegationID domain.ID) ([]domain.WorkReport, error) {
	query, args := `SELECT r.id,r.project_id,r.channel_id,r.task_id,d.task_revision,r.delegation_id,
		d.assignment_id,d.mandate_id,d.authority_generation,r.worker_member_id,r.worker_member_id,r.source_turn_id,'','',
		r.kind,r.summary,COALESCE(dl.message_id,''),COALESCE(r.delivery_id,''),r.created_at,'','{}'
		FROM task_work_reports r
		JOIN task_work_delegations d ON d.id=r.delegation_id
		LEFT JOIN deliveries dl ON dl.id=r.delivery_id
		WHERE r.project_id=? AND r.channel_id=? AND d.parent_delegation_id=? AND r.kind='delivered'`, []any{s.ProjectID, s.ChannelID, parentDelegationID}
	return readList(r, scanWorkReport, query+` ORDER BY r.created_at, r.id`, args...)
}

func (r repository) HasChildDelegationReportDelivery(s domain.Scope, parentDelegationID, deliveryID domain.ID) (bool, error) {
	query, args := `SELECT EXISTS(
		SELECT 1 FROM task_work_reports r
		JOIN task_work_delegations d ON d.id=r.delegation_id
		WHERE r.project_id=? AND r.channel_id=? AND d.parent_delegation_id=? AND r.delivery_id=? AND r.kind='delivered'`, []any{s.ProjectID, s.ChannelID, parentDelegationID, deliveryID}
	return readOne(r, scanBool, query+`)`, args...)
}

const workReportSelect = `WITH reports(id,project_id,channel_id,task_id,task_revision,delegation_id,
		assignment_id,mandate_id,authority_generation,member_id,author_id,turn_id,attempt_id,coordinator_id,
		kind,summary,notice_id,delivery_id,created_at,outcome) AS (
			SELECT r.id,r.project_id,r.channel_id,r.task_id,d.task_revision,r.delegation_id,
				d.assignment_id,d.mandate_id,d.authority_generation,r.worker_member_id,r.worker_member_id,r.source_turn_id,'','',
				r.kind,r.summary,COALESCE(dl.message_id,''),COALESCE(r.delivery_id,''),r.created_at,''
			FROM task_work_reports r JOIN task_work_delegations d ON d.id=r.delegation_id
			LEFT JOIN deliveries dl ON dl.id=r.delivery_id
			WHERE r.project_id=?1 AND r.channel_id=?2 AND r.task_id=?3
			UNION ALL
			SELECT h.id,h.project_id,h.channel_id,h.task_id,h.task_revision,'',h.assignment_id,h.mandate_id,
				h.authority_generation,h.owner_member_id,m.sender_id,h.author_turn_id,h.author_attempt_id,h.coordinator_member_id,
				'handback',h.summary,h.notice_message_id,COALESCE(dl.id,''),h.created_at,''
			FROM task_work_handbacks h JOIN messages m ON m.id=h.notice_message_id
			LEFT JOIN deliveries dl ON dl.message_id=h.notice_message_id AND dl.project_id=h.project_id
				AND dl.channel_id=h.channel_id AND dl.recipient_member_id=h.coordinator_member_id
			WHERE h.project_id=?1 AND h.channel_id=?2 AND h.task_id=?3
		UNION ALL
 SELECT id,project_id,channel_id,task_id,task_revision,'',assignment_id,mandate_id,authority_generation,owner_member_id,
 author_id,author_turn_id,author_attempt_id,coordinator_member_id,'handback',summary,notice_message_id,COALESCE(delivery_id,''),created_at,outcome
 FROM task_owner_reports WHERE task_id=?3 AND project_id=?1 AND channel_id=?2
 ) SELECT *,COALESCE((SELECT payload_json FROM audit_events WHERE entity_type='work_report' AND entity_id=reports.id
 AND event_type='output' AND project_id=reports.project_id AND channel_id=reports.channel_id ORDER BY seq DESC LIMIT 1),'{}')
 FROM reports WHERE 1=1`

func scanWorkReport(row scanner) (w domain.WorkReport, err error) {
	err = row.Scan(&w.ID, &w.ProjectID, &w.ChannelID, &w.TaskID, &w.TaskRevision, &w.DelegationID,
		&w.AssignmentID, &w.MandateID, &w.AuthorityGeneration, &w.MemberID, &w.AuthorID, &w.AuthorTurnID, &w.AuthorAttemptID,
		&w.CoordinatorMemberID, &w.Kind, &w.Report, &w.NoticeMessageID, &w.DeliveryID, when(&w.CreatedAt), &w.Outcome, jsonInto(&w.WorkOutput))
	return
}

func (r repository) WorkReport(s domain.Scope, task, report domain.ID) (domain.WorkReport, error) {
	return readOne(r, scanWorkReport, workReportSelect+` AND id=?`, s.ProjectID, s.ChannelID, task, report)
}

func (r repository) WorkReports(s domain.Scope, task domain.ID, q domain.PageQuery) (domain.Page[domain.WorkReport], error) {
	return readPage(r, scanWorkReport, q, func(w domain.WorkReport) []string { return timeKey(w.CreatedAt, w.ID) },
		workReportSelect, "created_at, id", s.ProjectID, s.ChannelID, task)
}

func (r repository) RebindRetriedDelegations(w domain.Wakeup, turn domain.Turn) error {
	return r.exec(`UPDATE task_work_delegations AS d SET author_turn_id=?1, author_attempt_id=?2
  WHERE d.author_turn_id=?3 AND d.parent_delegation_id IS NULL AND d.task_id=?4
    AND d.project_id=?5 AND d.channel_id=?6 AND d.assignment_id=?7 AND d.owner_member_id=?8
    AND EXISTS(SELECT 1 FROM turns prior JOIN turns current ON current.wakeup_id=prior.wakeup_id
        AND current.delivery_id=prior.delivery_id AND current.member_id=prior.member_id
        AND current.task_id=prior.task_id AND current.project_id=prior.project_id AND current.channel_id=prior.channel_id
      JOIN wakeups wake ON wake.id=current.wakeup_id AND wake.member_id=d.owner_member_id
        AND wake.reason='authorized_work' AND wake.assignment_id=d.assignment_id AND wake.task_id=d.task_id
        AND wake.state='claimed' AND wake.attempt_id=?2
      JOIN attempts a ON a.id=?2 AND a.turn_id=current.id AND a.task_revision=d.task_revision
        AND a.assignment_id=d.assignment_id AND a.task_id=d.task_id
      WHERE prior.id=?3 AND prior.state='not_started' AND prior.accepted_at IS NULL
        AND current.id=?1 AND current.state='starting')`,
		turn.ID, w.AttemptID, w.RetryOfTurnID, w.TaskID, w.ProjectID, w.ChannelID, w.AssignmentID, w.MemberID)
}

func (r repository) InsertDelegation(d domain.WorkDelegation) error {
	depth := d.Depth
	if depth <= 0 {
		depth = 1
	}
	if err := r.change(`INSERT INTO task_work_delegations(id,project_id,channel_id,task_id,task_revision,assignment_id,mandate_id,
		authority_generation,owner_member_id,parent_delegation_id,delegator_member_id,depth,author_turn_id,author_attempt_id,member_id,question,
		max_delegations,ordinal,delivery_id,created_at) SELECT ?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,
		(SELECT COALESCE(MAX(ordinal),0)+1 FROM task_work_delegations WHERE project_id=? AND channel_id=? AND task_id=?),dl.id,?
		FROM deliveries dl WHERE dl.id=? AND dl.project_id=? AND dl.channel_id=? AND dl.recipient_member_id=?
		AND (? IS NULL OR dl.message_id=?)`, domain.PreconditionFailed, d.ID, d.ProjectID, d.ChannelID,
		d.TaskID, d.TaskRevision, d.AssignmentID, d.MandateID, d.AuthorityGeneration, d.OwnerMemberID,
		nullZero(d.ParentDelegationID), d.DirectDelegator(), depth, d.AuthorTurnID, nullZero(d.AuthorAttemptID),
		d.DelegateMemberID, d.Question, d.MaxDelegations, d.ProjectID, d.ChannelID, d.TaskID,
		stamp(d.CreatedAt), d.DeliveryID, d.ProjectID, d.ChannelID, d.DelegateMemberID,
		nullZero(d.NoticeMessageID), d.NoticeMessageID); err != nil {
		return err
	}
	return nil
}

func (r repository) InsertWorkReport(w domain.WorkReport) error {
	if w.DelegationID == "" && w.Outcome != "" {
		return r.change(`INSERT INTO task_owner_reports(id,project_id,channel_id,task_id,task_revision,assignment_id,mandate_id,authority_generation,
 owner_member_id,author_id,author_turn_id,author_attempt_id,coordinator_member_id,outcome,summary,notice_message_id,delivery_id,created_at)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, domain.Invalid, w.ID, w.ProjectID, w.ChannelID, w.TaskID, w.TaskRevision, w.AssignmentID, w.MandateID,
			w.AuthorityGeneration, w.MemberID, w.AuthorID, w.AuthorTurnID, w.AuthorAttemptID, w.CoordinatorMemberID, w.Outcome, w.Report, w.NoticeMessageID, nullZero(w.DeliveryID), stamp(w.CreatedAt))
	}
	if w.DelegationID == "" {
		return r.change(`INSERT INTO task_work_handbacks(id,project_id,channel_id,task_id,task_revision,assignment_id,
			mandate_id,authority_generation,owner_member_id,author_turn_id,author_attempt_id,coordinator_member_id,summary,
			notice_message_id,created_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, domain.Invalid,
			w.ID, w.ProjectID, w.ChannelID, w.TaskID, w.TaskRevision, w.AssignmentID, w.MandateID, w.AuthorityGeneration,
			w.MemberID, w.AuthorTurnID, w.AuthorAttemptID, w.CoordinatorMemberID, w.Report, w.NoticeMessageID,
			stamp(w.CreatedAt))
	}
	return r.change(`INSERT INTO task_work_reports(id,delegation_id,project_id,channel_id,task_id,worker_member_id,
		source_turn_id,kind,summary,ordinal,delivery_id,created_at)
		SELECT ?,d.id,d.project_id,d.channel_id,d.task_id,d.member_id,t.id,'delivered',?,
		(SELECT COALESCE(MAX(ordinal),0)+1 FROM task_work_reports WHERE delegation_id=d.id),dl.id,?
		FROM task_work_delegations d JOIN deliveries dl ON dl.project_id=d.project_id AND dl.channel_id=d.channel_id
 AND dl.recipient_member_id=d.delegator_member_id
		JOIN turns t ON t.project_id=d.project_id AND t.channel_id=d.channel_id AND t.task_id=d.task_id AND t.member_id=d.member_id
		WHERE d.id=? AND d.project_id=? AND d.channel_id=? AND d.task_id=? AND d.member_id=?
		AND dl.id=? AND (? IS NULL OR dl.message_id=?) AND t.id=?`, domain.PreconditionFailed,
		w.ID, w.Report, stamp(w.CreatedAt), w.DelegationID, w.ProjectID, w.ChannelID,
		w.TaskID, w.MemberID, w.DeliveryID, nullZero(w.NoticeMessageID), w.NoticeMessageID, w.AuthorTurnID)
}
