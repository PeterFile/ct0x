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

func (r repository) SubmissionReceipts(s domain.Scope, ids []domain.ID) ([]domain.SubmissionReceipt, error) {
	return readList(r, func(row scanner) (x domain.SubmissionReceipt, err error) {
		err = row.Scan(&x.TaskID, &x.TaskRevision, &x.SubmissionID, &x.SourceMessageID, &x.AnswerMessageID, &x.Pending, jsonInto(&x.AnswerReview))
		return
	}, `WITH requested AS (SELECT value FROM json_each(?))
		SELECT d.task_id,d.task_revision,s.id AS submission_id,d.source_message_id,
			COALESCE(d.answer_reply_message_id,'') AS answer_message_id,
			d.status='open' AND (`+decisionPolicyCurrent+`) AND (`+decisionTaskCurrent+`) AS pending,
			`+decisionReviewReceipt+` AS answer_review
		FROM decisions d JOIN submissions s ON s.id=d.question_json->>'submission_id'
			AND s.task_id=d.task_id AND s.task_revision=d.task_revision AND s.project_id=d.project_id AND s.channel_id=d.channel_id
		WHERE d.project_id=? AND d.channel_id=? AND d.recipient_id='user' AND d.question_json->>'action'='review_submission'
			AND (d.source_message_id IN requested OR d.answer_reply_message_id IN requested)
	`, jsonArray(ids), s.ProjectID, s.ChannelID)
}
