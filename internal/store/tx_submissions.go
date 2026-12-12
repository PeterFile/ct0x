package store

import "agentworkspace/internal/domain"

const submissionArtifacts = `COALESCE((SELECT json_group_array(json_object('artifact_id',a.artifact_id,'version_id',a.version_id)
	ORDER BY a.artifact_id,a.version_id) FROM submission_artifacts a WHERE a.submission_id=s.id),'[]')`

const submissionSelect = `SELECT s.id,s.attempt_id,s.summary,s.task_id,s.task_revision,s.submitted_by,s.created_at,` + submissionArtifacts +
	` FROM submissions s WHERE s.project_id=? AND s.channel_id=?`

func scanSubmission(row scanner) (s domain.Submission, err error) {
	err = row.Scan(&s.ID, &s.AttemptID, &s.Summary, &s.TaskID, &s.TaskRevision, &s.SubmittedBy, when(&s.CreatedAt), jsonInto(&s.Artifacts))
	return
}

func (r repository) Submission(s domain.Scope, id domain.ID) (domain.Submission, error) {
	query, args := submissionSelect+` AND s.id=?`, []any{s.ProjectID, s.ChannelID, id}
	return readOne(r, scanSubmission, query, args...)
}

func (r repository) SubmissionSealSequence(s domain.Scope, submission domain.ID) (int64, error) {
	return readOne(r, func(row scanner) (seq int64, err error) {
		err = row.Scan(&seq)
		return
	}, `SELECT COALESCE(MIN(m.sequence),0) FROM submissions s
		JOIN decisions d ON d.project_id=s.project_id AND d.channel_id=s.channel_id AND d.task_id=s.task_id
			AND d.task_revision=s.task_revision AND d.question_json->>'submission_id'=s.id
		JOIN messages m ON m.id=d.source_message_id AND m.project_id=d.project_id AND m.channel_id=d.channel_id
 AND m.sender_id=d.author_member_id
		WHERE s.project_id=? AND s.channel_id=? AND s.id=? AND d.kind='decision' AND d.relay='task_owner'
			AND d.question_json->>'action'=? AND d.author_member_id=? AND m.source_kind=?`,
		s.ProjectID, s.ChannelID, submission, domain.ReviewSubmission, domain.Platform, domain.SourcePlatform)
}

func (r repository) Submissions(s domain.Scope, task domain.ID, q domain.PageQuery) (domain.Page[domain.Submission], error) {
	query, args := submissionSelect+` AND s.task_id=?`, []any{s.ProjectID, s.ChannelID, task}

	return readPage(r, scanSubmission, q, func(s domain.Submission) []string { return timeKey(s.CreatedAt, s.ID) }, query, "s.created_at, s.id", args...)
}

func (r repository) InsertSubmission(s domain.Scope, x domain.Submission) error {
	if err := r.exec(`INSERT INTO submissions(id,project_id,channel_id,task_id,task_revision,attempt_id,summary,submitted_by,created_at)
		VALUES(?,?,?,?,?,?,?,?,?)`, x.ID, s.ProjectID, s.ChannelID, x.TaskID, x.TaskRevision, x.AttemptID, x.Summary, x.SubmittedBy, stamp(x.CreatedAt)); err != nil {
		return err
	}
	return r.exec(`INSERT INTO submission_artifacts(submission_id,artifact_id,version_id,project_id,channel_id)
		SELECT ?,value->>'artifact_id',value->>'version_id',?,? FROM json_each(?)`, x.ID, s.ProjectID, s.ChannelID, jsonArray(x.Artifacts))
}

type verificationEvidence struct {
	Evidence             string    `json:"evidence,omitempty"`
	RequestID            domain.ID `json:"request_id,omitempty"`
	TurnID               domain.ID `json:"turn_id,omitempty"`
	AttemptID            domain.ID `json:"attempt_id,omitempty"`
	PolicyID             domain.ID `json:"policy_id,omitempty"`
	DeliveryID           domain.ID `json:"delivery_id,omitempty"`
	ArtifactReadSequence int64     `json:"artifact_read_sequence,omitempty"`
	Automatic            bool      `json:"automatic,omitempty"`
}

const verificationColumns = `SELECT v.id,v.submission_id,v.kind,v.outcome,v.evidence_json,v.task_id,v.verifier_id,v.created_at,
	s.task_revision,` + submissionArtifacts

const verificationTables = ` FROM verifications v
	JOIN submissions s ON s.id=v.submission_id AND s.task_id=v.task_id AND s.project_id=v.project_id AND s.channel_id=v.channel_id`

const verificationScope = ` WHERE v.project_id=? AND v.channel_id=?`

const verificationHistory = `WITH verdicts AS MATERIALIZED (
	SELECT id,submission_id,verifier_id,evidence_json->>'request_id' AS request_id
	FROM verifications WHERE project_id=? AND channel_id=? AND task_id=? AND outcome<>'pending' AND id<>evidence_json->>'request_id'
	)` + verificationColumns + `,
	COALESCE(run.state,CASE WHEN request_wake.state='suppressed' THEN 'not_started' END,''),
	COALESCE(run.id,''),COALESCE(attempt.id,''),COALESCE(verdict.id,'')` + verificationTables + `
	LEFT JOIN wakeups request_wake ON request_wake.delivery_id=v.evidence_json->>'delivery_id'
		AND v.outcome='pending' AND v.id=v.evidence_json->>'request_id'
		AND request_wake.project_id=v.project_id AND request_wake.channel_id=v.channel_id
		AND request_wake.task_id=v.task_id AND request_wake.member_id=v.verifier_id
		AND request_wake.reason='` + domain.VerifierWakeupPrefix + `' || v.id
	LEFT JOIN attempts attempt ON attempt.id=CASE WHEN request_wake.id IS NOT NULL THEN request_wake.attempt_id ELSE (
		SELECT a.id FROM attempts a
		JOIN turns t ON t.id=a.turn_id AND t.member_id=a.actor_id
		JOIN wakeups w ON w.id=t.wakeup_id AND w.attempt_id=a.id
		WHERE v.outcome='pending' AND v.id=v.evidence_json->>'request_id'
		AND a.task_id=v.task_id AND a.task_revision=s.task_revision AND a.project_id=v.project_id AND a.channel_id=v.channel_id
		AND a.actor_id=v.verifier_id AND w.task_id=v.task_id AND w.reason='` + domain.VerifierWakeupPrefix + `' || v.id LIMIT 1
	) END
	LEFT JOIN turns run ON run.id=attempt.turn_id
	LEFT JOIN verdicts verdict ON v.outcome='pending' AND v.id=v.evidence_json->>'request_id'
		AND verdict.request_id=v.id AND verdict.submission_id=v.submission_id AND verdict.verifier_id=v.verifier_id` + verificationScope

func scanVerification(row scanner) (v domain.Verification, err error) {
	err = scanVerificationColumns(row, &v)
	return
}

func scanVerificationColumns(row scanner, v *domain.Verification, extra ...any) error {
	var evidence verificationEvidence
	err := row.Scan(append([]any{&v.ID, &v.SubmissionID, &v.Kind, &v.Outcome, jsonInto(&evidence), &v.TaskID, &v.VerifierID, when(&v.CreatedAt),
		&v.TaskRevision, jsonInto(&v.Artifacts)}, extra...)...)
	v.Evidence, v.RequestID, v.TurnID, v.AttemptID, v.PolicyID = evidence.Evidence, evidence.RequestID, evidence.TurnID, evidence.AttemptID, evidence.PolicyID
	v.DeliveryID, v.ArtifactReadSequence = evidence.DeliveryID, evidence.ArtifactReadSequence
	v.Automatic = evidence.Automatic
	return err
}

func (r repository) Verifications(s domain.Scope, task domain.ID, q domain.PageQuery) (domain.Page[domain.Verification], error) {
	query, args := verificationHistory+` AND v.task_id=?`, []any{s.ProjectID, s.ChannelID, task, s.ProjectID, s.ChannelID, task}
	return readPage(r, func(row scanner) (v domain.Verification, err error) {
		var turnID, attemptID domain.ID
		err = scanVerificationColumns(row, &v, &v.ExecutionState, &turnID, &attemptID, &v.VerdictID)
		if v.ExecutionState != "" {
			v.TurnID, v.AttemptID = turnID, attemptID
		}
		return
	}, q, func(v domain.Verification) []string { return timeKey(v.CreatedAt, v.ID) }, query, "v.created_at, v.id", args...)
}

func (r repository) Verification(s domain.Scope, id domain.ID) (domain.Verification, error) {
	query, args := verificationColumns+verificationTables+verificationScope+` AND v.id=?`, []any{s.ProjectID, s.ChannelID, id}
	return readOne(r, scanVerification, query, args...)
}

func (r repository) InsertVerification(s domain.Scope, v domain.Verification) error {
	evidence := verificationEvidence{Evidence: v.Evidence, RequestID: v.RequestID, TurnID: v.TurnID, AttemptID: v.AttemptID,
		PolicyID: v.PolicyID, DeliveryID: v.DeliveryID, ArtifactReadSequence: v.ArtifactReadSequence, Automatic: v.Automatic}
	query := `INSERT INTO verifications(id,project_id,channel_id,task_id,submission_id,verifier_id,kind,outcome,evidence_json,created_at)
		SELECT ?,project_id,channel_id,task_id,id,?,?,?,?,? FROM submissions s
		WHERE id=? AND task_id=? AND project_id=? AND channel_id=?`
	args := []any{v.ID, v.VerifierID, v.Kind, v.Outcome, asJSON(evidence), stamp(v.CreatedAt), v.SubmissionID, v.TaskID, s.ProjectID, s.ChannelID}
	if v.RequestID != "" && v.RequestID != v.ID {
		return r.change(query+` AND NOT EXISTS(SELECT 1 FROM verifications v WHERE v.task_id=s.task_id
			AND v.project_id=s.project_id AND v.channel_id=s.channel_id AND v.id<>? AND v.evidence_json->>'request_id'=?)`,
			domain.Conflict, append(args, v.RequestID, v.RequestID)...)
	}
	return r.change(query, domain.NotFound, args...)
}

func (r repository) Reviews(s domain.Scope, task domain.ID, q domain.PageQuery) (domain.Page[domain.Review], error) {
	query, args := `SELECT r.id,r.submission_id,r.outcome,r.reason,r.task_id,r.task_revision,r.reviewed_by,
		COALESCE((SELECT child_task_id FROM task_lineage WHERE parent_task_id=r.task_id AND kind='repair'
		AND parent_review_id=r.id AND project_id=r.project_id AND channel_id=r.channel_id ORDER BY created_at,id LIMIT 1),''),
		r.created_at FROM reviews r WHERE r.project_id=? AND r.channel_id=? AND r.task_id=?`, []any{s.ProjectID, s.ChannelID, task}

	return readPage(r, func(row scanner) (r domain.Review, err error) {
		err = row.Scan(&r.ID, &r.SubmissionID, &r.Outcome, &r.Reason, &r.TaskID, &r.TaskRevision, &r.ReviewedBy, &r.RepairTaskID, when(&r.CreatedAt))
		r.Repair = r.RepairTaskID != ""
		return
	}, q, func(r domain.Review) []string { return timeKey(r.CreatedAt, r.ID) }, query, "r.created_at, r.id", args...)
}

func (r repository) InsertReview(s domain.Scope, x domain.Review) error {
	return r.exec(`INSERT INTO reviews(id,project_id,channel_id,task_id,task_revision,submission_id,outcome,reviewed_by,reason,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?)`, x.ID, s.ProjectID, s.ChannelID, x.TaskID, x.TaskRevision, x.SubmissionID, x.Outcome,
		x.ReviewedBy, x.Reason, stamp(x.CreatedAt))
}

const completedSnapshotCheck = `json_set(x.snapshot,'$.request_id',v.evidence_json->>'request_id')=pin.payload_json->'data'
	AND EXISTS(SELECT 1 FROM turns t JOIN audit_events cmd
		ON cmd.entity_type='turn' AND cmd.entity_id=t.id AND cmd.project_id=t.project_id AND cmd.channel_id=t.channel_id
		WHERE t.id=v.evidence_json->>'turn_id' AND t.member_id=v.verifier_id AND t.task_id=v.task_id
		AND t.project_id=v.project_id AND t.channel_id=v.channel_id AND t.state='succeeded' AND t.receipt_json<>''
		AND cmd.event_type='` + domain.NativeVerificationCommandEvent + `' AND cmd.actor_id='platform'
		AND cmd.payload_json->>'request_id'=pin.entity_id AND cmd.payload_json->>'submission_id'=v.submission_id
		AND cmd.payload_json->>'exit_code'=0)`

func (r repository) SubmissionReceipts(s domain.Scope, ids []domain.ID) ([]domain.SubmissionReceipt, error) {
	return readList(r, func(row scanner) (x domain.SubmissionReceipt, err error) {
		err = row.Scan(&x.TaskID, &x.TaskRevision, &x.SubmissionID, &x.SourceMessageID, &x.AnswerMessageID, &x.Pending, jsonInto(&x.AnswerReview), jsonInto(&x.Verifications))
		return
	}, `WITH requested AS (SELECT value FROM json_each(?)),
	receipts AS MATERIALIZED (
		SELECT d.task_id,d.task_revision,s.id AS submission_id,s.submitted_by,d.owner_member_id,d.source_message_id,
			COALESCE(d.answer_reply_message_id,'') AS answer_message_id,
			d.status='open' AND (`+decisionPolicyCurrent+`) AND (`+decisionTaskCurrent+`) AS pending,
			`+decisionReviewReceipt+` AS answer_review,
			(SELECT payload_json->'data' FROM audit_events WHERE entity_type='submission' AND entity_id=s.id
				AND project_id=s.project_id AND channel_id=s.channel_id AND actor_id='platform'
				AND event_type='`+domain.NativeVerificationSubmissionEvent+`' ORDER BY seq DESC LIMIT 1) AS snapshot
		FROM decisions d JOIN submissions s ON s.id=d.question_json->>'submission_id'
			AND s.task_id=d.task_id AND s.task_revision=d.task_revision AND s.project_id=d.project_id AND s.channel_id=d.channel_id
		WHERE d.project_id=? AND d.channel_id=? AND d.recipient_id='user' AND d.question_json->>'action'='review_submission'
			AND (d.source_message_id IN requested OR d.answer_reply_message_id IN requested)
	),
	checks AS MATERIALIZED (
		SELECT v.id,v.submission_id,v.verifier_id,v.outcome,v.evidence_json->>'request_id' AS request_id
		FROM verifications v JOIN receipts x ON x.submission_id=v.submission_id AND x.task_id=v.task_id
		LEFT JOIN audit_events pin ON pin.entity_type='verification' AND pin.entity_id=v.evidence_json->>'request_id'
			AND pin.project_id=v.project_id AND pin.channel_id=v.channel_id AND pin.actor_id='platform'
			AND pin.event_type='`+domain.NativeVerificationTargetEvent+`'
		WHERE v.verifier_id<>x.submitted_by AND v.verifier_id IS NOT x.owner_member_id
			AND (v.outcome<>'passed' OR v.evidence_json->>'request_id' IS NULL
				OR (x.snapshot IS NULL AND pin.seq IS NULL) OR (`+completedSnapshotCheck+`))
			AND (v.outcome='pending' OR trim(v.evidence_json->>'evidence',char(9,10,13,32))<>'')
			AND NOT EXISTS(SELECT 1 FROM task_work_delegations d JOIN task_work_reports w ON w.delegation_id=d.id
				WHERE d.task_id=x.task_id AND d.task_revision=x.task_revision AND d.member_id=v.verifier_id AND w.kind='delivered')
			AND NOT EXISTS(SELECT 1 FROM workspace_operations o WHERE o.task_id=x.task_id
				AND o.task_revision=x.task_revision AND o.member_id=v.verifier_id)
			AND NOT EXISTS(SELECT 1 FROM submission_artifacts a JOIN artifact_versions av ON av.id=a.version_id
				WHERE a.submission_id=x.submission_id AND av.author_id=v.verifier_id)
	)
	SELECT x.task_id,x.task_revision,x.submission_id,x.source_message_id,x.answer_message_id,x.pending,x.answer_review,
		(SELECT json_group_array(DISTINCT v.outcome) FROM checks v WHERE v.submission_id=x.submission_id
			AND (v.outcome<>'pending' OR NOT EXISTS(SELECT 1 FROM checks verdict
				WHERE verdict.submission_id=v.submission_id AND verdict.verifier_id=v.verifier_id
				AND verdict.request_id=v.id AND verdict.outcome<>'pending')))
	FROM receipts x`, jsonArray(ids), s.ProjectID, s.ChannelID)
}
