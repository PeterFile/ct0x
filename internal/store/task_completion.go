package store

import "agentworkspace/internal/domain"

const writeNeedsReconciliation = `(w.outcome='applied_sync_error' OR (w.outcome='unknown' AND NOT EXISTS(
	SELECT 1 FROM turns r JOIN attempts a ON a.turn_id=r.id AND a.state=r.state
	WHERE w.error_code='changed_confirmed' AND NULLIF(w.finished_at,'') IS NOT NULL
	AND r.id=w.turn_id AND r.project_id=w.project_id AND r.channel_id=w.channel_id
	AND r.task_id=w.task_id AND r.member_id=w.member_id AND r.state IN ('failed_reconciled','aborted_after_crash')
	AND a.id=w.attempt_id AND a.task_id=w.task_id AND a.task_revision=w.task_revision AND a.assignment_id=w.assignment_id
	AND NOT EXISTS(SELECT 1 FROM resource_claims c WHERE c.turn_id=r.id))))`

const pendingWorkspaceWrite = `(w.outcome='pending' OR ` + writeNeedsReconciliation + `)`

const taskDiscussionWakes = `FROM channel_discussion_events e
	JOIN channel_discussion_events root ON root.origin_message_id=e.origin_message_id AND root.step=1
	JOIN attempts a ON a.turn_id=root.message_json->>'task_turn_id' AND a.project_id=e.project_id AND a.channel_id=e.channel_id
	JOIN deliveries dl ON dl.message_id=e.message_id AND dl.project_id=e.project_id AND dl.channel_id=e.channel_id
	JOIN wakeups w ON ` + discussionWakeJoin

func (r repository) TaskForDiscussionWake(w domain.Wakeup) (domain.ID, error) {
	return readOne(r, func(row scanner) (id domain.ID, err error) {
		err = row.Scan(&id)
		return
	}, `SELECT COALESCE((SELECT a.task_id `+taskDiscussionWakes+`
		WHERE w.id=? AND w.project_id=? AND w.channel_id=?),'')`, w.ID, w.ProjectID, w.ChannelID)
}

func (r repository) TaskWorkPending(a domain.Attempt) (bool, error) {
	return readOne(r, func(row scanner) (pending bool, err error) {
		err = row.Scan(&pending)
		return
	}, `SELECT EXISTS(SELECT 1 FROM turns WHERE task_id=?1 AND state IN `+activeRunStates+`)
		OR EXISTS(SELECT 1 FROM attempts WHERE task_id=?1 AND state IN `+activeRunStates+`)
		OR EXISTS(SELECT 1 FROM resource_claims c JOIN turns t ON t.id=c.turn_id WHERE t.task_id=?1)
		OR EXISTS(SELECT 1 FROM workspace_operations w WHERE w.task_id=?1 AND w.project_id=?2 AND w.channel_id=?3
			AND `+pendingWorkspaceWrite+`)
		OR EXISTS(SELECT 1 FROM wakeups WHERE task_id=?1 AND assignment_id=?4 AND state IN ('pending','claimed'))
		OR EXISTS(SELECT 1 FROM channel_dispatch_intents WHERE state='pending' AND project_id=?2 AND channel_id=?3
			AND COALESCE(NULLIF(input_json->>'subarea_id',''),input_json->>'task_id')=?1)
		OR EXISTS(SELECT 1 FROM task_work_inputs WHERE task_id=?1 AND assignment_id=?4 AND task_revision=?5 AND status='pending')
		OR EXISTS(SELECT 1 `+taskDiscussionWakes+` WHERE a.task_id=?1 AND a.project_id=?2 AND a.channel_id=?3
			AND a.assignment_id=?4 AND a.task_revision=?5 AND w.state IN ('pending','claimed'))
		OR EXISTS(SELECT 1 FROM decisions d WHERE d.author_turn_id=?6 AND d.task_id=?1 AND d.status='answered'
			AND d.question_json->>'action'='native_reply' AND `+nativeAnswerProgress+`<>'resumed')
		OR EXISTS(SELECT 1 `+decisionFrom+` WHERE d.project_id=?2 AND d.channel_id=?3 AND d.task_id=?1
			AND `+pendingDecisionFilter+`)`,
		a.TaskID, a.ProjectID, a.ChannelID, a.AssignmentID, a.TaskRevision, a.TurnID, nowUTC())
}
