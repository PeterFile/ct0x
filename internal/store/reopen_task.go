package store

import "agentworkspace/internal/domain"

func (r repository) ReopenTask(t domain.Task, previous domain.Attempt, owner domain.ID) error {
	if err := r.change(`UPDATE tasks SET status='open', active_attempt_id=completed_attempt_id,
	completed_attempt_id=NULL, completed_at=NULL, assignee_member_id=?1
	WHERE id=?2 AND project_id=?3 AND channel_id=?4 AND status='completed'
	  AND completed_attempt_id=?5 AND revision=?6 AND assignee_member_id=?7
	  AND EXISTS (SELECT 1 FROM assignments a JOIN attempts p ON p.assignment_id=a.id
		WHERE a.task_id=tasks.id AND a.status='completed' AND a.worker_member_id=?7
		AND p.id=?5 AND p.state='succeeded' AND p.task_id=tasks.id AND p.task_revision=?6)`,
		domain.PreconditionFailed, owner, t.ID, t.ProjectID, t.ChannelID, previous.ID, t.Revision, t.AssigneeMemberID); err != nil {
		return err
	}
	if owner != t.AssigneeMemberID {
		return nil
	}
	if err := r.change(`UPDATE assignments SET status='active', ended_at=NULL
	WHERE id=? AND task_id=? AND worker_member_id=? AND status='completed'
	AND EXISTS (SELECT 1 FROM mandates g WHERE g.id=assignments.mandate_id AND g.status='active'
	  AND g.assignee_member_id=assignments.worker_member_id AND g.task_revision_at_admission=?)`,
		domain.PreconditionFailed, previous.AssignmentID, t.ID, owner, t.Revision); err != nil {
		return err
	}
	if previous.Worktree != nil {
		return nil
	}
	return r.exec(`UPDATE sessions SET archived_at=NULL WHERE task_id=? AND member_id=? AND native_session_id<>''
	AND archived_at=? AND id=(SELECT session_id FROM turns WHERE id=? AND state='succeeded')`,
		t.ID, owner, optionalTime(t.CompletedAt), previous.TurnID)
}
