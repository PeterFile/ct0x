package store

import (
	"database/sql"

	"agentworkspace/internal/domain"
)

const automaticVerificationQueue = `
CREATE TABLE IF NOT EXISTS automatic_verification_queue (
	seq INTEGER PRIMARY KEY,
	submission_id TEXT NOT NULL UNIQUE,
	project_id TEXT NOT NULL,
	channel_id TEXT NOT NULL,
	thread_id TEXT NOT NULL,
	task_id TEXT NOT NULL,
	policy_id TEXT NOT NULL,
	policy_revision INTEGER NOT NULL CHECK(policy_revision > 0),
	verifier_id TEXT NOT NULL,
	FOREIGN KEY(submission_id, project_id, channel_id)
		REFERENCES submissions(id, project_id, channel_id) ON DELETE CASCADE
) STRICT`

func initializeAutomaticVerificationQueue(db *sql.DB) error {
	_, err := db.Exec(automaticVerificationQueue)
	return err
}

func (r repository) AutomaticVerificationQueue(after int64, limit int) ([]domain.AutomaticVerification, error) {
	return readList(r, func(row scanner) (job domain.AutomaticVerification, err error) {
		err = row.Scan(&job.Sequence, &job.SubmissionID, &job.ProjectID, &job.ChannelID, &job.ThreadID,
			&job.TaskID, &job.PolicyID, &job.PolicyRevision, &job.VerifierMemberID, &job.NodeID)
		return
	}, `SELECT q.seq,q.submission_id,q.project_id,q.channel_id,q.thread_id,q.task_id,q.policy_id,q.policy_revision,q.verifier_id,p.node_id
		FROM automatic_verification_queue q JOIN projects p ON p.id=q.project_id
		WHERE q.seq>? ORDER BY q.seq LIMIT ?`, after, limit)
}

func (r repository) EnqueueAutomaticVerification(job domain.AutomaticVerification) error {
	project, err := r.Project(job.ProjectID)
	if err != nil {
		return err
	}
	if project.NodeID != job.NodeID {
		return domain.PreconditionFailed
	}
	return r.exec(`INSERT INTO automatic_verification_queue(
		submission_id,project_id,channel_id,thread_id,task_id,policy_id,policy_revision,verifier_id)
		VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(submission_id) DO NOTHING`,
		job.SubmissionID, job.ProjectID, job.ChannelID, job.ThreadID, job.TaskID, job.PolicyID, job.PolicyRevision, job.VerifierMemberID)
}

func (r repository) FinishAutomaticVerification(job domain.AutomaticVerification) error {
	return r.change(`DELETE FROM automatic_verification_queue WHERE seq=? AND submission_id=? AND project_id=?
		AND channel_id=? AND thread_id=? AND task_id=? AND policy_id=? AND policy_revision=? AND verifier_id=?
		AND EXISTS(SELECT 1 FROM projects p WHERE p.id=automatic_verification_queue.project_id AND p.node_id=?)`,
		domain.NotFound, job.Sequence, job.SubmissionID, job.ProjectID, job.ChannelID, job.ThreadID,
		job.TaskID, job.PolicyID, job.PolicyRevision, job.VerifierMemberID, job.NodeID)
}

func (r repository) HasVerificationRequest(job domain.AutomaticVerification) (bool, error) {
	return readOne(r, func(row scanner) (found bool, err error) {
		err = row.Scan(&found)
		return
	}, `SELECT EXISTS(SELECT 1 FROM verifications v JOIN projects p ON p.id=v.project_id
		WHERE p.node_id=? AND v.project_id=? AND v.channel_id=? AND v.task_id=?
		AND v.submission_id=? AND v.verifier_id=? AND v.outcome='pending' AND v.id=v.evidence_json->>'request_id'
		AND v.evidence_json->>'policy_id'=?)`,
		job.NodeID, job.ProjectID, job.ChannelID, job.TaskID, job.SubmissionID, job.VerifierMemberID, job.PolicyID)
}

func (r repository) InProgressAutomaticVerification(scope domain.Scope, node domain.ExecutionNodeID, task, policy domain.ID, in domain.VerificationRequestInput) (domain.Verification, error) {
	id, err := readOne(r, func(row scanner) (id domain.ID, err error) {
		err = row.Scan(&id)
		return
	}, `SELECT v.id FROM verifications v JOIN projects p ON p.id=v.project_id
		JOIN wakeups w ON w.delivery_id=v.evidence_json->>'delivery_id' AND w.project_id=v.project_id
			AND w.channel_id=v.channel_id AND w.task_id=v.task_id AND w.member_id=v.verifier_id
			AND w.thread_id=? AND w.reason='`+domain.VerifierWakeupPrefix+`' || v.id
		WHERE p.node_id=? AND v.project_id=? AND v.channel_id=? AND v.task_id=? AND v.submission_id=? AND v.verifier_id=?
			AND v.outcome='pending' AND v.id=v.evidence_json->>'request_id' AND v.evidence_json->>'policy_id'=?
			AND v.evidence_json->>'automatic'=1 AND w.state IN (?,?)
		ORDER BY v.created_at,v.id LIMIT 1`,
		scope.ThreadID, node, scope.ProjectID, scope.ChannelID, task, in.SubmissionID, in.VerifierMemberID, policy,
		domain.WakeupPending, domain.WakeupClaimed)
	if err != nil {
		return domain.Verification{}, err
	}
	return r.Verification(scope, id)
}
