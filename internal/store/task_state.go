package store

import "agentworkspace/internal/domain"

const taskStateIndexes = `CREATE INDEX IF NOT EXISTS idx_task_pending_wakeups
	ON wakeups(project_id,channel_id,task_id,assignment_id) WHERE state IN ('pending','claimed');
	CREATE INDEX IF NOT EXISTS idx_task_decisions
	ON decisions(project_id,channel_id,task_id,task_revision,status) WHERE task_id IS NOT NULL;`

const taskDiscussionScope = taskDiscussionWakes + ` WHERE a.id=t.active_attempt_id AND a.task_id=t.id
	AND a.project_id=t.project_id AND a.channel_id=t.channel_id AND a.task_revision=t.revision`

const taskWakeupPending = `(EXISTS (
	SELECT 1 FROM wakeups w JOIN assignments a ON a.id=w.assignment_id
	WHERE w.project_id=t.project_id AND w.channel_id=t.channel_id AND w.task_id=t.id
	AND w.state IN ('pending','claimed') AND a.task_id=t.id AND a.status='active')
	OR (t.active_attempt_id IS NOT NULL AND EXISTS (SELECT 1 ` + taskDiscussionScope + ` AND w.state='pending')))`

const taskPauseEvent = `SELECT event_type FROM audit_events WHERE entity_type='task_pause' AND entity_id=t.id ORDER BY seq DESC LIMIT 1`

const taskPhase = `CASE
	WHEN t.status='completed' THEN 'completed'
	WHEN t.status='cancelled' THEN 'stopped'
	WHEN EXISTS (SELECT 1 FROM turns x WHERE x.project_id=t.project_id AND x.channel_id=t.channel_id
		AND x.task_id=t.id AND x.state='unknown')
		OR (t.active_attempt_id IS NOT NULL AND EXISTS (SELECT 1 ` + taskDiscussionScope + `
			AND w.state='claimed' AND EXISTS (SELECT 1 FROM turns y WHERE y.wakeup_id=w.id AND y.state='unknown')))
		OR EXISTS (SELECT 1 FROM workspace_operations w WHERE w.project_id=t.project_id
			AND w.channel_id=t.channel_id AND w.task_id=t.id AND ` + writeNeedsReconciliation + `) THEN 'blocked'
	WHEN EXISTS (SELECT 1` + decisionFrom + ` WHERE d.project_id=t.project_id AND d.channel_id=t.channel_id
		AND d.task_id=t.id AND d.task_revision=t.revision AND ` + pendingDecisionFilter + `) THEN 'waiting_answer'
	WHEN t.status='handover_pending' THEN 'blocked'
	WHEN EXISTS (SELECT 1 FROM decisions d JOIN turns x ON x.id=d.author_turn_id AND x.task_id=t.id
		WHERE d.project_id=t.project_id AND d.channel_id=t.channel_id AND d.task_id=t.id
		AND d.task_revision=t.revision AND d.status='answered'
		AND (x.state IN ('starting','running','cancel_requested') OR EXISTS (
			SELECT 1 FROM attempts a WHERE a.id=t.active_attempt_id AND a.turn_id=x.id))
		AND d.question_json->>'action'='native_reply' AND ` + nativeAnswerProgress + `<>'resumed') THEN 'blocked'
	WHEN EXISTS (SELECT 1 FROM turns x WHERE x.project_id=t.project_id AND x.channel_id=t.channel_id
		AND x.task_id=t.id AND x.state IN ('starting','running','cancel_requested'))
		OR (t.active_attempt_id IS NOT NULL AND EXISTS (SELECT 1 ` + taskDiscussionScope + ` AND w.state='claimed')) THEN 'running'
	WHEN EXISTS (SELECT 1 FROM workspace_operations op WHERE op.project_id=t.project_id
		AND op.channel_id=t.channel_id AND op.task_id=t.id AND op.outcome='pending') THEN 'blocked'
	WHEN EXISTS (SELECT 1 FROM assignments a JOIN mandates m ON m.id=a.mandate_id
		WHERE a.task_id=t.id AND a.status='active' AND (m.status<>'active' OR
			m.task_revision_at_admission<>t.revision OR m.assignee_member_id IS NOT a.worker_member_id OR (
				(m.authority_kind='project_policy_preauth' OR t.workspace_write OR json_array_length(m.grant_ids_json)>0)
				AND CAST(m.policy_revision AS INTEGER)<>COALESCE((SELECT cp.revision FROM channel_policies cp
					WHERE cp.project_id=t.project_id AND cp.channel_id=t.channel_id AND ` + currentPolicy + `),0))
			OR EXISTS (
				SELECT 1 FROM json_each(m.grant_ids_json) ref LEFT JOIN workspace_grants g
				ON g.id=ref.value AND g.project_id=t.project_id AND g.channel_id=t.channel_id
				AND g.member_id=a.worker_member_id AND g.status='active' WHERE g.id IS NULL))) THEN 'blocked'
	WHEN (` + taskPauseEvent + `)='pause_requested' THEN 'blocked'
	WHEN ` + taskWakeupPending + ` THEN 'queued'
	WHEN EXISTS (SELECT 1 FROM attempts a WHERE a.id=t.active_attempt_id AND a.state IN (
		'not_started','failed','aborted','truncated','failed_reconciled','aborted_after_crash')) THEN 'failed'
	WHEN t.active_attempt_id IS NOT NULL OR EXISTS (SELECT 1 FROM task_work_inputs i JOIN assignments a ON a.id=i.assignment_id
		WHERE i.task_id=t.id AND i.task_revision=t.revision AND i.status='pending' AND a.status='active') THEN 'blocked'
	ELSE 'queued' END`

func (r repository) TaskView(scope domain.Scope, id domain.ID) (domain.TaskDetails, error) {
	task, err := r.Task(scope, id)
	if err != nil {
		return task, err
	}
	task.HandoverPending = task.Status == domain.TaskHandoverPending
	var queued bool
	status, err := readOne(r, func(row scanner) (status domain.TaskStatus, err error) {
		err = row.Scan(&status, &queued)
		return
	}, `SELECT `+taskPhase+`,`+taskWakeupPending+` FROM tasks t
		WHERE t.project_id=? AND t.channel_id=? AND t.id=?`, nowUTC(), scope.ProjectID, scope.ChannelID, id)
	if err != nil {
		return task, err
	}
	task.Startable = task.Status == domain.TaskOpen && task.Mandate != nil && task.Assignment != nil &&
		task.Mandate.ID == task.Assignment.MandateID && !queued &&
		(status == domain.TaskQueued || status == domain.TaskFailed)
	task.Status = status
	return task, nil
}
