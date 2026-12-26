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

const outcomeSchema = `CREATE TABLE IF NOT EXISTS task_owner_reports (
 seq INTEGER PRIMARY KEY,
 id TEXT NOT NULL UNIQUE,
 project_id TEXT NOT NULL,
 channel_id TEXT NOT NULL,
 task_id TEXT NOT NULL,
 task_revision INTEGER NOT NULL,
 assignment_id TEXT NOT NULL,
 mandate_id TEXT NOT NULL,
 authority_generation INTEGER NOT NULL,
 owner_member_id TEXT NOT NULL,
 author_id TEXT NOT NULL,
 author_turn_id TEXT NOT NULL,
 author_attempt_id TEXT NOT NULL,
 coordinator_member_id TEXT NOT NULL,
 outcome TEXT NOT NULL CHECK(outcome IN ('completed','partial','blocked','awaiting_review')),
 summary TEXT NOT NULL CHECK(length(CAST(summary AS BLOB)) BETWEEN 1 AND 8192),
 notice_message_id TEXT NOT NULL UNIQUE REFERENCES messages(id),
 delivery_id TEXT REFERENCES deliveries(id),
 created_at TEXT NOT NULL,
 FOREIGN KEY(assignment_id,task_id,project_id,channel_id,owner_member_id)
 REFERENCES assignments(id,task_id,project_id,channel_id,worker_member_id),
 FOREIGN KEY(author_turn_id,project_id,channel_id,owner_member_id) REFERENCES turns(id,project_id,channel_id,member_id),
 FOREIGN KEY(author_attempt_id,task_id,project_id,channel_id,task_revision) REFERENCES attempts(id,task_id,project_id,channel_id,task_revision)
 ) STRICT;
 CREATE INDEX IF NOT EXISTS idx_owner_reports_task ON task_owner_reports(project_id,channel_id,task_id,assignment_id,seq);`

const unverifiedOwnerSplit = `EXISTS (SELECT 1 FROM task_work_delegations d
 JOIN root_budget_deliveries b ON b.delivery_id=d.delivery_id AND b.directed=0 AND b.delegation_depth=1
 WHERE d.task_id=t.id AND d.assignment_id=e.assignment_id AND d.task_revision=t.revision
 AND d.parent_delegation_id IS NULL
 AND EXISTS (SELECT 1 FROM audit_events g, json_each(g.payload_json,'$.depends_on') dep
 WHERE g.entity_type='delegation_gate' AND g.entity_id=d.delivery_id
 AND dep.value='` + string(domain.OwnerPrerequisite) + `'
 AND ((g.event_type='` + domain.DelegationWaiting + `' AND d.author_turn_id=e.author_turn_id)
 OR (g.event_type='active' AND json_extract(g.payload_json,'$.prerequisite_report_ids['||dep.key||']')=e.id)))
 AND NOT EXISTS (SELECT 1 FROM task_work_reports r JOIN turns source ON source.id=r.source_turn_id
 WHERE r.delegation_id=d.id AND r.kind='delivered' AND source.state='succeeded' AND source.cancel_requested_at IS NULL))`

const taskOutcome = `SELECT CASE
 WHEN e.outcome='awaiting_review' THEN 'partial'
 WHEN e.outcome='completed' AND (e.task_revision<>t.revision OR ` + unverifiedOwnerSplit + ` OR
 (e.author_attempt_id<>t.active_attempt_id AND NOT (
 EXISTS (SELECT 1 FROM turns x JOIN wakeups w ON w.id=x.wakeup_id WHERE x.id=a.turn_id
 AND w.reason='delegation_report' AND w.id='` + domain.DelegationBatchIDPrefix + `'||e.author_turn_id)
 AND NOT EXISTS (SELECT 1 FROM task_work_delegations d WHERE d.task_id=t.id AND d.assignment_id=e.assignment_id
 AND d.task_revision=t.revision AND NOT EXISTS (SELECT 1 FROM task_work_reports r WHERE r.delegation_id=d.id AND r.kind='delivered'))
 ))) THEN 'partial' ELSE e.outcome END
 FROM task_owner_reports e JOIN attempts a ON a.id=t.active_attempt_id AND a.assignment_id=e.assignment_id
 WHERE e.task_id=t.id AND e.project_id=t.project_id AND e.channel_id=t.channel_id
 ORDER BY e.seq DESC LIMIT 1`

func (r repository) UnfinishedDelegationSummaries() ([]domain.Attempt, error) {
	return readList(r, scanAttempt, `SELECT `+attemptColumns+` FROM tasks t
 JOIN attempts a ON a.id=t.active_attempt_id AND a.task_id=t.id AND a.task_revision=t.revision
 JOIN turns x ON x.id=a.turn_id JOIN wakeups w ON w.id=x.wakeup_id
 WHERE t.status='open' AND a.state='succeeded' AND w.reason='delegation_report'
 AND (`+taskOutcome+`)='completed' ORDER BY t.id`)
}

func (r repository) OwnerOutcome(a domain.Attempt) (domain.TaskStatus, error) {
	return readOne(r, func(row scanner) (s domain.TaskStatus, err error) { err = row.Scan(&s); return },
		`SELECT COALESCE((`+taskOutcome+`), CASE WHEN
 EXISTS (SELECT 1 FROM audit_events WHERE entity_type='assignment_request' AND entity_id=?5 AND project_id=t.project_id AND channel_id=t.channel_id)
 OR EXISTS (SELECT 1 FROM task_message_links l WHERE l.task_id=t.id AND l.reason='handoff' AND l.linked_by<>t.assignee_member_id)
 OR EXISTS (SELECT 1 FROM task_work_delegations d WHERE d.task_id=t.id AND d.assignment_id=?5 AND d.task_revision=t.revision
 AND NOT EXISTS (SELECT 1 FROM task_work_reports r WHERE r.delegation_id=d.id AND r.kind='delivered'))
 THEN 'partial' ELSE '' END) FROM tasks t WHERE t.id=?1 AND t.active_attempt_id=?2 AND t.project_id=?3 AND t.channel_id=?4`, a.TaskID, a.ID, a.ProjectID, a.ChannelID, a.AssignmentID)
}

const taskPhase = `CASE
	WHEN t.status='completed' THEN 'completed'
	WHEN t.status='cancelled' THEN 'stopped'
	WHEN EXISTS (SELECT 1 FROM turns x WHERE x.project_id=t.project_id AND x.channel_id=t.channel_id
		AND x.task_id=t.id AND x.state='unknown')
		OR (t.active_attempt_id IS NOT NULL AND EXISTS (SELECT 1 ` + taskDiscussionScope + `
			AND w.state='claimed' AND EXISTS (SELECT 1 FROM turns y WHERE y.wakeup_id=w.id AND y.state='unknown'))) THEN 'blocked'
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
	WHEN EXISTS (SELECT 1 FROM assignments a JOIN mandates m ON m.id=a.mandate_id
		WHERE a.task_id=t.id AND a.status='active' AND (m.status<>'active' OR
			m.task_revision_at_admission<>t.revision OR m.assignee_member_id IS NOT a.worker_member_id)) THEN 'blocked'
	WHEN (` + taskPauseEvent + `)='pause_requested' THEN 'blocked'
	` + taskDependencyPhase + `
	WHEN ` + failedExecutorSwitch + ` THEN 'failed'
	WHEN ` + taskWakeupPending + ` THEN 'queued'
	WHEN EXISTS (SELECT 1 FROM attempts a WHERE a.id=t.active_attempt_id AND a.state IN ` + failedAttemptStates + `) THEN 'failed'
	WHEN (` + taskOutcome + `) ='partial' THEN 'partial'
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
		err = row.Scan(&status, &queued, jsonInto(&task.DependsOn), jsonInto(&task.Warnings))
		return
	}, `SELECT `+taskPhase+`,`+taskWakeupPending+`,`+taskDependencyIDs+`,`+taskDependencyWarnings+` FROM tasks t
		WHERE t.project_id=? AND t.channel_id=? AND t.id=?`, nowUTC(), scope.ProjectID, scope.ChannelID, id)
	if err != nil {
		return task, err
	}
	task.Startable = task.Status == domain.TaskOpen && task.Mandate != nil && task.Assignment != nil &&
		task.Mandate.ID == task.Assignment.MandateID && !queued &&
		(status == domain.TaskQueued || status == domain.TaskFailed)
	if status == domain.TaskFailed && task.Assignment != nil {
		x, err := r.CurrentExecutorSwitch(task.Assignment.ID)
		if err != nil {
			return task, err
		}
		if x.Status == domain.SwitchReady {
			failed, err := r.ExecutorRetrySource(task, x)
			if err != nil {
				return task, err
			}
			task.Startable = failed.ID != ""
			if task.Startable {
				task.RetryExecutorSwitch = &x.ExecutorSwitch
			}
		}
	}
	task.Status = status
	return task, nil
}
