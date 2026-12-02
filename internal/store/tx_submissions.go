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
	query, args := taskThreadFilter(submissionSelect+` AND s.id=?`, s, "s.task_id", s.ProjectID, s.ChannelID, id)
	return readOne(r, scanSubmission, query, args...)
}

func (r repository) Submissions(s domain.Scope, task domain.ID, q domain.PageQuery) (domain.Page[domain.Submission], error) {
	query, args := taskThreadFilter(submissionSelect+` AND s.task_id=?`, s, "s.task_id", s.ProjectID, s.ChannelID, task)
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
	Evidence  string    `json:"evidence,omitempty"`
	RequestID domain.ID `json:"request_id,omitempty"`
	TurnID    domain.ID `json:"turn_id,omitempty"`
	AttemptID domain.ID `json:"attempt_id,omitempty"`
	PolicyID  domain.ID `json:"policy_id,omitempty"`
}

const verificationSelect = `SELECT v.id,v.submission_id,v.kind,v.outcome,v.evidence_json,v.task_id,v.verifier_id,v.created_at,
	s.task_revision,` + submissionArtifacts + ` FROM verifications v
	JOIN submissions s ON s.id=v.submission_id AND s.task_id=v.task_id AND s.project_id=v.project_id AND s.channel_id=v.channel_id
	WHERE v.project_id=? AND v.channel_id=?`

func scanVerification(row scanner) (v domain.Verification, err error) {
	var evidence verificationEvidence
	err = row.Scan(&v.ID, &v.SubmissionID, &v.Kind, &v.Outcome, jsonInto(&evidence), &v.TaskID, &v.VerifierID, when(&v.CreatedAt),
		&v.TaskRevision, jsonInto(&v.Artifacts))
	v.Evidence, v.RequestID, v.TurnID, v.AttemptID, v.PolicyID = evidence.Evidence, evidence.RequestID, evidence.TurnID, evidence.AttemptID, evidence.PolicyID
	return
}

func (r repository) Verifications(s domain.Scope, task domain.ID, q domain.PageQuery) (domain.Page[domain.Verification], error) {
	query, args := taskThreadFilter(verificationSelect+` AND v.task_id=?`, s, "v.task_id", s.ProjectID, s.ChannelID, task)
	return readPage(r, scanVerification, q, func(v domain.Verification) []string { return timeKey(v.CreatedAt, v.ID) }, query, "v.created_at, v.id", args...)
}

func (r repository) Verification(s domain.Scope, id domain.ID) (domain.Verification, error) {
	query, args := taskThreadFilter(verificationSelect+` AND v.id=?`, s, "v.task_id", s.ProjectID, s.ChannelID, id)
	return readOne(r, scanVerification, query, args...)
}

func (r repository) InsertVerification(s domain.Scope, v domain.Verification) error {
	evidence := verificationEvidence{Evidence: v.Evidence, RequestID: v.RequestID, TurnID: v.TurnID, AttemptID: v.AttemptID, PolicyID: v.PolicyID}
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
	query, args := taskThreadFilter(`SELECT r.id,r.submission_id,r.outcome,r.reason,r.task_id,r.task_revision,r.reviewed_by,
		COALESCE((SELECT child_task_id FROM task_lineage WHERE parent_task_id=r.task_id AND kind='repair'
		AND parent_review_id=r.id AND project_id=r.project_id AND channel_id=r.channel_id ORDER BY created_at,id LIMIT 1),''),
		r.created_at FROM reviews r WHERE r.project_id=? AND r.channel_id=? AND r.task_id=?`, s, "r.task_id", s.ProjectID, s.ChannelID, task)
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
