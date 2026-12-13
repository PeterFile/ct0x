package store

import (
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

const decisionColumns = `d.id,d.project_id,d.channel_id,p.name,c.name,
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
	) END,
	(SELECT json_object('attempt_id',a.id,'revision',seal.payload_json->>'revision')
		FROM submissions sub JOIN attempts a ON a.id=sub.attempt_id
		JOIN audit_events seal ON seal.project_id=sub.project_id AND seal.channel_id=sub.channel_id AND seal.entity_id=sub.id
			AND seal.entity_type='submission' AND seal.event_type='submission_worktree'
		WHERE d.question_json->>'action'='review_submission' AND sub.id=d.question_json->>'submission_id'
		AND sub.project_id=d.project_id AND sub.channel_id=d.channel_id AND sub.task_id=d.task_id
		AND sub.task_revision=d.task_revision AND a.worktree_state='active'
		ORDER BY seal.seq DESC LIMIT 1)`

const decisionFrom = ` FROM decisions d
	JOIN projects p ON p.id=d.project_id JOIN channels c ON c.id=d.channel_id AND c.project_id=d.project_id`

const decisionSelect = `SELECT ` + decisionColumns + `,NULL,NULL` + decisionFrom

func scanDecision(row scanner) (d domain.Decision, err error) {
	err = row.Scan(&d.ID, &d.ProjectID, &d.ChannelID, &d.ProjectName, &d.ChannelName, &d.AnswerProgress, &d.AuthorName, &d.TaskID, &d.TaskRevision, &d.AssignmentID,
		&d.MandateID, &d.AuthorityGeneration, &d.OwnerMemberID, &d.Kind, &d.Relay, &d.Status, &d.SourceMessageID, &d.AuthorMemberID,
		&d.AuthorTurnID, &d.Version, jsonInto(&d.Question), &d.AnswerID, &d.AnswerText, &d.AnswerOptionIndex, &d.AnswerMessageID,
		when(&d.CreatedAt), maybeWhen(&d.ExpiresAt), maybeWhen(&d.AnsweredAt), maybeWhen(&d.WithdrawnAt), &d.NativeReplyState, jsonInto(&d.Answers), jsonInto(&d.Worktree), jsonInto(&d.UnavailableOptionIndices), jsonInto(&d.AnswerReview))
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
	AND t.revision=d.task_revision AND t.status NOT IN ('cancelled','accepted')
	AND ((d.kind='handover' AND t.status IN ('open','submitted','handover_pending'))
		OR (d.kind<>'handover' AND t.status<>'handover_pending'))
	AND (COALESCE(d.question_json->>'action','')<>'review_submission' OR
		(t.status='submitted' AND t.current_submission_id=d.question_json->>'submission_id'))
	AND (COALESCE(d.question_json->>'action','')<>'authorize_work' OR
		(t.status='open' AND NOT EXISTS(SELECT 1 FROM mandates m WHERE m.task_id=t.id AND m.status='active')))
	AND (d.mandate_id IS NULL OR EXISTS(SELECT 1 FROM mandates m WHERE m.id=d.mandate_id
		AND m.task_id=t.id AND m.authority_generation=d.authority_generation AND m.status='active'))
	AND (d.assignment_id IS NULL OR d.kind='handover' OR EXISTS(SELECT 1 FROM assignments a
		WHERE a.id=d.assignment_id AND a.task_id=t.id AND a.status='active')))`

const decisionMemberCurrent = `cm.project_id=d.project_id AND cm.channel_id=d.channel_id AND cm.status='active'`

const decisionOwnerCurrent = `d.owner_member_id IS NULL OR d.kind='handover' OR COALESCE(d.question_json->>'action','')='review_submission'
	OR EXISTS(SELECT 1 FROM channel_members cm WHERE cm.id=d.owner_member_id AND ` + decisionMemberCurrent + `)`

const ordinaryDecisionGap = `d.kind='decision' AND d.relay='origin_channel' AND d.task_id IS NULL AND d.task_revision IS NULL
	AND d.assignment_id IS NULL AND d.mandate_id IS NULL AND d.authority_generation IS NULL
	AND d.owner_member_id IS NOT NULL AND d.author_turn_id IS NOT NULL AND COALESCE(d.question_json->>'action','')=''`

const appendDecisionVersion = `json_insert(version_history_json,'$[#]',
	json_object('version',version,'question',json(question_json),'owner_member_id',owner_member_id))`

const decisionSource = `SELECT 1 FROM messages source
	WHERE source.id=d.source_message_id AND source.project_id=d.project_id AND source.channel_id=d.channel_id`

const decisionSourceCurrent = `EXISTS(` + decisionSource + `)`

const decisionRequiresWrite = `(COALESCE(d.question_json->>'policy_operation','')='workspace_write'
	OR COALESCE(d.question_json->>'$.requested_task.workspace_write',0)=1)`

const decisionDirectoryAuthorization = `COALESCE(d.question_json->>'action','')='authorize_work'
	AND (` + decisionRequiresWrite + ` OR COALESCE(d.question_json->>'policy_operation','')='read_only_investigation')`

const decisionGrantOptions = ` FROM json_each(d.question_json,'$.options') opt
	WHERE opt.value->>'effect' IN ('authorize','authorize_permanent','authorize_project')`

const decisionDirectoryOptionCurrent = `((opt.value->>'effect'='authorize_project' AND COALESCE(opt.value->>'grant_id','')=''
    AND EXISTS(SELECT 1 FROM channel_members cm WHERE cm.id=opt.value->>'member_id' AND ` + decisionMemberCurrent + `))
    OR EXISTS(SELECT 1 FROM workspace_grants g
	JOIN channel_members cm ON cm.id=g.member_id
	WHERE g.id=opt.value->>'grant_id' AND g.project_id=d.project_id AND g.channel_id=d.channel_id
	AND g.member_id=opt.value->>'member_id' AND g.status='active'
	AND ` + decisionMemberCurrent + ` AND (g.scope='read_write' OR NOT ` + decisionRequiresWrite + `)))`

const decisionGrantCurrent = `NOT (` + decisionDirectoryAuthorization + `)
	OR NOT EXISTS(SELECT 1` + decisionGrantOptions + ` AND (COALESCE(opt.value->>'grant_id','')<>'' OR opt.value->>'effect'='authorize_project'))
	OR EXISTS(SELECT 1` + decisionGrantOptions + ` AND ` + decisionDirectoryOptionCurrent + `)`

const decisionUnavailableOptions = `CASE WHEN ` + decisionDirectoryAuthorization + ` THEN (
	SELECT json_group_array(opt.key ORDER BY opt.key)` + decisionGrantOptions + ` AND NOT ` + decisionDirectoryOptionCurrent + `) END`

const decisionReviewReceipt = `(SELECT json_object('outcome',r.outcome,'reason',r.reason,'repair',json(
	CASE WHEN EXISTS(SELECT 1 FROM task_lineage l WHERE l.parent_task_id=r.task_id AND l.kind='repair'
		AND l.parent_review_id=r.id AND l.parent_submission_id=r.submission_id AND l.authorization_kind='review_request'
		AND l.project_id=r.project_id AND l.channel_id=r.channel_id) THEN 'true' ELSE 'false' END))
	FROM reviews r WHERE d.question_json->>'action'='review_submission' AND r.submission_id=d.question_json->>'submission_id'
	AND r.task_id=d.task_id AND r.task_revision=d.task_revision AND r.project_id=d.project_id AND r.channel_id=d.channel_id
	AND r.reviewed_by='user')`

func (r repository) PendingDecisions(s domain.Scope, q domain.PageQuery) (domain.Page[domain.Decision], error) {
	query, args := decisionScope(`SELECT `+decisionColumns+`,`+decisionUnavailableOptions+`,NULL`+decisionFrom+` WHERE d.recipient_id='user' AND d.status='open'
		AND p.archived_at IS NULL AND c.archived_at IS NULL AND (d.expires_at IS NULL OR d.expires_at>?)
		AND `+decisionPolicyCurrent+` AND (`+decisionTaskCurrent+`) AND (`+decisionOwnerCurrent+`)
		AND (`+decisionSourceCurrent+`) AND (`+decisionGrantCurrent+`)`, s)
	return readPage(r, scanDecision, q, func(d domain.Decision) []string { return timeKey(d.CreatedAt, d.ID) }, query, "d.created_at, d.id", append([]any{nowUTC()}, args...)...)
}

func (r repository) DecisionReceipts(s domain.Scope, q domain.PageQuery) (domain.Page[domain.Decision], error) {
	query, args := decisionScope(`SELECT `+decisionColumns+`,NULL,`+decisionReviewReceipt+decisionFrom+` WHERE d.recipient_id='user' AND d.status='answered'`, s)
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
		AND d.question_json->>'text'=? AND COALESCE(d.question_json->>'policy_revision',0)=?
		AND (`+decisionGrantCurrent+`)
		ORDER BY (d.question_json=?) DESC,d.created_at DESC,d.id DESC LIMIT 1`, d.ProjectID, d.ChannelID, d.Kind, d.Relay,
		nullZero(d.TaskID), nullZero(d.TaskRevision), nullZero(d.AssignmentID), nullZero(d.MandateID),
		nullZero(d.AuthorityGeneration), optionalTime(d.ExpiresAt), nowUTC(), nullZero(d.OwnerMemberID), question, d.AuthorTurnID != "", nullZero(d.AuthorTurnID),
		d.OwnerMemberID != "" && d.AuthorTurnID != "", question,
		d.Question.Text, d.Question.PolicyRevision, question)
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

const delegationSelect = `SELECT d.id,d.project_id,d.channel_id,d.task_id,d.task_revision,d.assignment_id,d.mandate_id,
		d.authority_generation,d.owner_member_id,COALESCE(d.parent_delegation_id,''),d.delegator_member_id,d.depth,
		notice.sender_id,d.author_turn_id,COALESCE(d.author_attempt_id,''),d.member_id,d.question,d.artifact_versions_json,
		delivery.message_id,d.delivery_id,d.max_delegations,CASE WHEN EXISTS(SELECT 1 FROM task_work_reports
		WHERE delegation_id=d.id AND kind='delivered') THEN 'reported'
        WHEN EXISTS(SELECT 1 FROM wakeups w WHERE w.delivery_id=d.delivery_id AND w.state='suppressed')
        THEN 'suppressed' ELSE 'active' END,d.created_at,
		COALESCE(dr.grant_id,''),COALESCE(dr.relative_path,''),COALESCE(dr.parent_root,''),COALESCE(dr.parent_key,''),COALESCE(dr.root_key,''),
		COALESCE(dr.resolved_root,''),COALESCE(dr.node_id,''),COALESCE(dr.writable,0)
		FROM task_work_delegations d JOIN deliveries delivery ON delivery.id=d.delivery_id
		JOIN messages notice ON notice.id=delivery.message_id
		LEFT JOIN task_delegation_directory_reads dr ON dr.delegation_id=d.id
		WHERE d.project_id=? AND d.channel_id=?`

func scanDelegation(row scanner) (d domain.WorkDelegation, err error) {
	var dir domain.DelegationDirectoryRead
	var writable int
	err = row.Scan(&d.ID, &d.ProjectID, &d.ChannelID, &d.TaskID, &d.TaskRevision, &d.AssignmentID, &d.MandateID,
		&d.AuthorityGeneration, &d.OwnerMemberID, &d.ParentDelegationID, &d.DelegatorMemberID, &d.Depth,
		&d.AuthorID, &d.AuthorTurnID, &d.AuthorAttemptID, &d.DelegateMemberID, &d.Question,
		jsonInto(&d.Artifacts), &d.NoticeMessageID, &d.DeliveryID, &d.MaxDelegations, &d.Status, when(&d.CreatedAt),
		&dir.GrantID, &dir.Path, &dir.ParentRoot, &dir.ParentKey, &dir.RootKey, &dir.ResolvedRoot, &dir.NodeID, &writable)
	if err == nil && dir.GrantID != "" {
		dir.Writable = writable != 0
		if dir.Writable {
			d.DirectoryWrite = &dir
		} else {
			d.DirectoryRead = &dir
		}
	}
	return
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
		r.kind,r.summary,r.artifact_versions_json,COALESCE(dl.message_id,''),COALESCE(r.delivery_id,''),r.created_at
		FROM task_work_reports r
		JOIN task_work_delegations d ON d.id=r.delegation_id
		LEFT JOIN deliveries dl ON dl.id=r.delivery_id
		WHERE r.project_id=? AND r.channel_id=? AND d.parent_delegation_id=? AND r.kind='delivered'`, []any{s.ProjectID, s.ChannelID, parentDelegationID}
	return readList(r, func(row scanner) (w domain.WorkReport, err error) {
		err = row.Scan(&w.ID, &w.ProjectID, &w.ChannelID, &w.TaskID, &w.TaskRevision, &w.DelegationID,
			&w.AssignmentID, &w.MandateID, &w.AuthorityGeneration, &w.MemberID, &w.AuthorID, &w.AuthorTurnID, &w.AuthorAttemptID,
			&w.CoordinatorMemberID, &w.Kind, &w.Report, jsonInto(&w.Artifacts), &w.NoticeMessageID, &w.DeliveryID, when(&w.CreatedAt))
		return
	}, query+` ORDER BY r.created_at, r.id`, args...)
}

func (r repository) HasChildDelegationReportDelivery(s domain.Scope, parentDelegationID, deliveryID domain.ID) (bool, error) {
	query, args := `SELECT EXISTS(
		SELECT 1 FROM task_work_reports r
		JOIN task_work_delegations d ON d.id=r.delegation_id
		WHERE r.project_id=? AND r.channel_id=? AND d.parent_delegation_id=? AND r.delivery_id=? AND r.kind='delivered'`, []any{s.ProjectID, s.ChannelID, parentDelegationID, deliveryID}
	return readOne(r, scanBool, query+`)`, args...)
}

func (r repository) WorkReports(s domain.Scope, task domain.ID, q domain.PageQuery) (domain.Page[domain.WorkReport], error) {
	query, args := `WITH reports(id,project_id,channel_id,task_id,task_revision,delegation_id,
		assignment_id,mandate_id,authority_generation,member_id,author_id,turn_id,attempt_id,coordinator_id,
		kind,summary,artifact_versions,notice_id,delivery_id,created_at) AS (
			SELECT r.id,r.project_id,r.channel_id,r.task_id,d.task_revision,r.delegation_id,
				d.assignment_id,d.mandate_id,d.authority_generation,r.worker_member_id,r.worker_member_id,r.source_turn_id,'','',
				r.kind,r.summary,r.artifact_versions_json,COALESCE(dl.message_id,''),COALESCE(r.delivery_id,''),r.created_at
			FROM task_work_reports r JOIN task_work_delegations d ON d.id=r.delegation_id
			LEFT JOIN deliveries dl ON dl.id=r.delivery_id
			WHERE r.project_id=? AND r.channel_id=? AND r.task_id=?
			UNION ALL
			SELECT h.id,h.project_id,h.channel_id,h.task_id,h.task_revision,'',h.assignment_id,h.mandate_id,
				h.authority_generation,h.owner_member_id,m.sender_id,h.author_turn_id,h.author_attempt_id,h.coordinator_member_id,
				'handback',h.summary,h.artifact_versions_json,h.notice_message_id,COALESCE(dl.id,''),h.created_at
			FROM task_work_handbacks h JOIN messages m ON m.id=h.notice_message_id
			LEFT JOIN deliveries dl ON dl.message_id=h.notice_message_id AND dl.project_id=h.project_id
				AND dl.channel_id=h.channel_id AND dl.recipient_member_id=h.coordinator_member_id
			WHERE h.project_id=? AND h.channel_id=? AND h.task_id=?
		) SELECT * FROM reports WHERE 1=1`, []any{s.ProjectID, s.ChannelID, task, s.ProjectID, s.ChannelID, task}
	return readPage(r, func(row scanner) (w domain.WorkReport, err error) {
		err = row.Scan(&w.ID, &w.ProjectID, &w.ChannelID, &w.TaskID, &w.TaskRevision, &w.DelegationID,
			&w.AssignmentID, &w.MandateID, &w.AuthorityGeneration, &w.MemberID, &w.AuthorID, &w.AuthorTurnID, &w.AuthorAttemptID,
			&w.CoordinatorMemberID, &w.Kind, &w.Report, jsonInto(&w.Artifacts), &w.NoticeMessageID, &w.DeliveryID, when(&w.CreatedAt))
		return
	}, q, func(w domain.WorkReport) []string { return timeKey(w.CreatedAt, w.ID) }, query, "created_at, id", args...)
}

func (r repository) DeliveredWorkReportAuthors(s domain.Scope, task domain.ID, revision int64) ([]domain.ID, error) {
	return readList(r, func(row scanner) (member domain.ID, err error) {
		err = row.Scan(&member)
		return
	}, `SELECT DISTINCT d.member_id FROM task_work_delegations d
		WHERE d.project_id=?1 AND d.channel_id=?2 AND d.task_id=?3 AND d.task_revision=?4
		AND EXISTS(SELECT 1 FROM task_work_reports r WHERE r.delegation_id=d.id AND r.kind='delivered')
		UNION
		SELECT DISTINCT member_id FROM workspace_operations
		WHERE project_id=?1 AND channel_id=?2 AND task_id=?3 AND task_revision=?4`,
		s.ProjectID, s.ChannelID, task, revision)
}

func (r repository) InsertDelegation(d domain.WorkDelegation) error {
	depth := d.Depth
	if depth <= 0 {
		depth = 1
	}
	if err := r.change(`INSERT INTO task_work_delegations(id,project_id,channel_id,task_id,task_revision,assignment_id,mandate_id,
		authority_generation,owner_member_id,parent_delegation_id,delegator_member_id,depth,author_turn_id,author_attempt_id,member_id,question,
		artifact_versions_json,max_delegations,ordinal,delivery_id,created_at) SELECT ?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,
		(SELECT COALESCE(MAX(ordinal),0)+1 FROM task_work_delegations WHERE project_id=? AND channel_id=? AND task_id=?),dl.id,?
		FROM deliveries dl WHERE dl.id=? AND dl.project_id=? AND dl.channel_id=? AND dl.recipient_member_id=?
		AND (? IS NULL OR dl.message_id=?)
		AND NOT EXISTS(SELECT 1 FROM json_each(?) refs WHERE NOT EXISTS(
			SELECT 1 FROM artifact_versions v WHERE v.id=refs.value->>'version_id' AND v.artifact_id=refs.value->>'artifact_id'
			AND v.project_id=dl.project_id AND v.channel_id=dl.channel_id))`, domain.PreconditionFailed, d.ID, d.ProjectID, d.ChannelID,
		d.TaskID, d.TaskRevision, d.AssignmentID, d.MandateID, d.AuthorityGeneration, d.OwnerMemberID,
		nullZero(d.ParentDelegationID), d.DirectDelegator(), depth, d.AuthorTurnID, nullZero(d.AuthorAttemptID),
		d.DelegateMemberID, d.Question, jsonArray(d.Artifacts), d.MaxDelegations, d.ProjectID, d.ChannelID, d.TaskID,
		stamp(d.CreatedAt), d.DeliveryID, d.ProjectID, d.ChannelID, d.DelegateMemberID,
		nullZero(d.NoticeMessageID), d.NoticeMessageID, jsonArray(d.Artifacts)); err != nil {
		return err
	}
	dir := d.Directory()
	if dir == nil {
		return nil
	}
	writable := 0
	if d.DirectoryWrite != nil || dir.Writable {
		writable = 1
	}
	return r.change(`INSERT INTO task_delegation_directory_reads(delegation_id,grant_id,relative_path,parent_root,parent_key,root_key,resolved_root,node_id,writable)
		SELECT d.id,g.id,?,?,?,?,
			CASE WHEN ?<>'' THEN ? WHEN ?='.' THEN ? ELSE rtrim(?,'/')||'/'||? END,
			COALESCE(NULLIF(?,''),g.node_id),?
		FROM task_work_delegations d JOIN workspace_grants g ON g.id=?
		AND d.project_id=g.project_id AND d.channel_id=g.channel_id AND d.owner_member_id=g.member_id
		WHERE d.id=? AND g.status='active' AND (?=0 OR g.scope='read_write')`,
		domain.PreconditionFailed, dir.Path, dir.ParentRoot, dir.ParentKey, dir.RootKey,
		dir.ResolvedRoot, dir.ResolvedRoot, dir.Path, dir.ParentRoot, dir.ParentRoot, dir.Path,
		string(dir.NodeID), writable, dir.GrantID, d.ID, writable)
}

func (r repository) InsertWorkReport(w domain.WorkReport) error {
	if w.DelegationID == "" {
		return r.change(`INSERT INTO task_work_handbacks(id,project_id,channel_id,task_id,task_revision,assignment_id,
			mandate_id,authority_generation,owner_member_id,author_turn_id,author_attempt_id,coordinator_member_id,summary,
			artifact_versions_json,notice_message_id,created_at) SELECT ?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?
			WHERE NOT EXISTS(SELECT 1 FROM json_each(?) refs WHERE NOT EXISTS(
				SELECT 1 FROM artifact_versions v WHERE v.id=refs.value->>'version_id' AND v.artifact_id=refs.value->>'artifact_id'
				AND v.project_id=? AND v.channel_id=?))`, domain.Invalid,
			w.ID, w.ProjectID, w.ChannelID, w.TaskID, w.TaskRevision, w.AssignmentID, w.MandateID, w.AuthorityGeneration,
			w.MemberID, w.AuthorTurnID, w.AuthorAttemptID, w.CoordinatorMemberID, w.Report, jsonArray(w.Artifacts), w.NoticeMessageID,
			stamp(w.CreatedAt), jsonArray(w.Artifacts), w.ProjectID, w.ChannelID)
	}
	return r.change(`INSERT INTO task_work_reports(id,delegation_id,project_id,channel_id,task_id,worker_member_id,
		source_turn_id,kind,summary,artifact_versions_json,ordinal,delivery_id,created_at)
		SELECT ?,d.id,d.project_id,d.channel_id,d.task_id,d.member_id,t.id,'delivered',?,?,
		(SELECT COALESCE(MAX(ordinal),0)+1 FROM task_work_reports WHERE delegation_id=d.id),dl.id,?
		FROM task_work_delegations d JOIN deliveries dl ON dl.project_id=d.project_id AND dl.channel_id=d.channel_id
 AND dl.recipient_member_id=d.delegator_member_id
		JOIN turns t ON t.project_id=d.project_id AND t.channel_id=d.channel_id AND t.task_id=d.task_id AND t.member_id=d.member_id
		WHERE d.id=? AND d.project_id=? AND d.channel_id=? AND d.task_id=? AND d.member_id=?
		AND dl.id=? AND (? IS NULL OR dl.message_id=?) AND t.id=?
		AND NOT EXISTS(SELECT 1 FROM json_each(?) refs WHERE NOT EXISTS(
			SELECT 1 FROM artifact_versions v WHERE v.id=refs.value->>'version_id' AND v.artifact_id=refs.value->>'artifact_id'
			AND v.project_id=d.project_id AND v.channel_id=d.channel_id))`, domain.PreconditionFailed,
		w.ID, w.Report, jsonArray(w.Artifacts), stamp(w.CreatedAt), w.DelegationID, w.ProjectID, w.ChannelID,
		w.TaskID, w.MemberID, w.DeliveryID, nullZero(w.NoticeMessageID), w.NoticeMessageID, w.AuthorTurnID, jsonArray(w.Artifacts))
}
