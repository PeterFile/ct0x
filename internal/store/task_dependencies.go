package store

import "agentworkspace/internal/domain"

const taskDependencySchema = `CREATE TABLE IF NOT EXISTS task_dependencies (
	project_id TEXT NOT NULL,
	channel_id TEXT NOT NULL,
	task_id TEXT NOT NULL,
	prerequisite_id TEXT NOT NULL CHECK (prerequisite_id<>task_id),
	consumed_attempt_id TEXT,
	PRIMARY KEY(task_id,prerequisite_id),
	FOREIGN KEY(task_id,project_id,channel_id) REFERENCES tasks(id,project_id,channel_id) ON DELETE CASCADE,
	FOREIGN KEY(prerequisite_id,project_id,channel_id) REFERENCES tasks(id,project_id,channel_id) ON DELETE CASCADE,
	FOREIGN KEY(consumed_attempt_id,project_id,channel_id) REFERENCES attempts(id,project_id,channel_id) DEFERRABLE INITIALLY DEFERRED
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_task_dependents ON task_dependencies(prerequisite_id,task_id);`

const taskDependenciesWaiting = `EXISTS (
	SELECT 1 FROM task_dependencies e JOIN tasks p ON p.id=e.prerequisite_id
	WHERE e.task_id=t.id AND e.consumed_attempt_id IS NULL AND p.status<>'completed')`

const failedAttemptStates = `('not_started','failed','aborted','truncated','failed_reconciled','aborted_after_crash')`

const taskDependencyPhase = `WHEN ` + taskDependenciesWaiting + ` THEN CASE WHEN EXISTS (
	WITH RECURSIVE upstream(id) AS (
		SELECT prerequisite_id FROM task_dependencies WHERE task_id=t.id AND consumed_attempt_id IS NULL
		UNION
		SELECT e.prerequisite_id FROM upstream u JOIN tasks t ON t.id=u.id JOIN task_dependencies e ON e.task_id=t.id
		WHERE e.consumed_attempt_id IS NULL AND t.status='open' AND (` + taskPauseEvent + `) IS NOT 'pause_requested')
	SELECT 1 FROM upstream u JOIN tasks t ON t.id=u.id
	WHERE t.status='cancelled' OR (t.status='open' AND (` + taskPauseEvent + `) IS NOT 'pause_requested'
		AND EXISTS (SELECT 1 FROM attempts a WHERE a.id=t.active_attempt_id AND a.state IN ` + failedAttemptStates + `)
		AND (NOT ` + taskWakeupPending + ` OR ` + failedExecutorSwitch + `))
) THEN 'dependency_failed' ELSE 'waiting_dependencies' END`

const taskDependencyIDs = `(SELECT json_group_array(prerequisite_id ORDER BY prerequisite_id)
	FROM task_dependencies WHERE task_id=t.id)`

const taskDependencyWarnings = `(WITH RECURSIVE used(id,attempt) AS (
	SELECT prerequisite_id,consumed_attempt_id FROM task_dependencies WHERE task_id=t.id AND consumed_attempt_id IS NOT NULL
	UNION
	SELECT e.prerequisite_id,e.consumed_attempt_id FROM used u JOIN task_dependencies e ON e.task_id=u.id
	WHERE e.consumed_attempt_id IS NOT NULL)
	SELECT json_group_array(json_object('task_id',p.id,'title',p.title,'attempt_id',u.attempt) ORDER BY p.id,u.attempt)
	FROM used u JOIN tasks p ON p.id=u.id WHERE p.completed_attempt_id IS NOT u.attempt)`

const taskNotStarted = `t.status='open' AND t.assignee_member_id IS NOT NULL AND t.active_attempt_id IS NULL
	AND NOT EXISTS(SELECT 1 FROM attempts a WHERE a.task_id=t.id)`

func (r repository) TaskGraph(scope domain.Scope) (domain.TaskGraph, error) {
	nodes, err := readList(r, func(row scanner) (node domain.TaskGraphNode, err error) {
		err = row.Scan(&node.ID, &node.Title, &node.Status, &node.AssigneeMemberID, &node.PauseState, jsonInto(&node.DependsOn), &node.Editable, &node.ActiveAttemptID, maybeWhen(&node.CancelledAt), jsonInto(&node.Warnings))
		return
	}, `SELECT t.id,t.title,`+taskPhase+`,COALESCE(t.assignee_member_id,''),`+taskPauseStatus+`,`+taskDependencyIDs+`,
		`+taskNotStarted+` AND EXISTS(SELECT 1 FROM assignments a WHERE a.task_id=t.id AND a.status='active'),
		COALESCE(t.active_attempt_id,''),t.cancelled_at,`+taskDependencyWarnings+taskFrom+` ORDER BY t.created_at,t.id`, nowUTC(), scope.ProjectID, scope.ChannelID)
	return domain.TaskGraph{Nodes: nodes}, err
}

func (r repository) ReplaceTaskDependencies(task domain.Task, ids []domain.ID) error {
	editable, err := readOne(r, scanBool, `SELECT `+taskNotStarted+taskFrom+` AND t.id=?`, task.ProjectID, task.ChannelID, task.ID)
	if err != nil {
		return err
	}
	if !editable {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "只能修改已有负责人且尚未启动的任务依赖"}
	}
	requested := jsonArray(ids)
	valid, err := readOne(r, scanBool, `SELECT count(DISTINCT p.id)=? FROM json_each(?) i JOIN tasks p ON p.id=i.value
		WHERE p.project_id=? AND p.channel_id=? AND p.assignee_member_id IS NOT NULL`, len(ids), requested, task.ProjectID, task.ChannelID)
	if err != nil {
		return err
	}
	if !valid {
		return domain.Problem{Code: domain.Invalid, Message: "请选择本频道内已有负责人的前置任务，同一任务只能选择一次"}
	}
	cycle, err := readOne(r, scanBool, `WITH RECURSIVE ancestors(id) AS (
		SELECT value FROM json_each(?) UNION
		SELECT e.prerequisite_id FROM ancestors a JOIN task_dependencies e ON e.task_id=a.id)
		SELECT EXISTS(SELECT 1 FROM ancestors WHERE id=?)`, requested, task.ID)
	if err != nil {
		return err
	}
	if cycle {
		return domain.Problem{Code: domain.Invalid, Message: "这些前置任务会形成循环依赖，请更换选择"}
	}
	if err := r.exec(`DELETE FROM task_dependencies WHERE task_id=? AND consumed_attempt_id IS NULL`, task.ID); err != nil {
		return err
	}
	return r.exec(`INSERT INTO task_dependencies(project_id,channel_id,task_id,prerequisite_id)
		SELECT ?,?,?,value FROM json_each(?)`, task.ProjectID, task.ChannelID, task.ID, requested)
}

func (r repository) TaskDependencyState(scope domain.Scope, id domain.ID) (unclaimed bool, waiting bool, err error) {
	err = dbError(r.tx.QueryRowContext(r.ctx, `SELECT EXISTS(SELECT 1 FROM task_dependencies e WHERE e.task_id=t.id AND e.consumed_attempt_id IS NULL),
		`+taskDependenciesWaiting+taskFrom+` AND t.id=?`, scope.ProjectID, scope.ChannelID, id).Scan(&unclaimed, &waiting))
	return
}

func (r repository) ConsumeTaskDependencies(scope domain.Scope, id domain.ID) error {
	return r.exec(`UPDATE task_dependencies AS e SET consumed_attempt_id=(SELECT completed_attempt_id FROM tasks p WHERE p.id=e.prerequisite_id)
		WHERE e.project_id=? AND e.channel_id=? AND e.task_id=? AND e.consumed_attempt_id IS NULL`, scope.ProjectID, scope.ChannelID, id)
}

func (r repository) TaskDependencyResults(scope domain.Scope, id domain.ID) ([]domain.TaskDependencyResult, error) {
	return readList(r, func(row scanner) (result domain.TaskDependencyResult, err error) {
		err = row.Scan(&result.TaskID, &result.Title, &result.AttemptID, &result.SourceMessageID, &result.Summary)
		return
	}, `SELECT p.id,p.title,a.id,COALESCE(report.notice_message_id,msg.id,''),
		COALESCE(NULLIF(trim(report.summary),''),NULLIF(trim(msg.content),''),'前置任务已完成，未提供结论摘要。')
		FROM task_dependencies e JOIN tasks p ON p.id=e.prerequisite_id
		JOIN attempts a ON a.id=e.consumed_attempt_id AND a.task_id=p.id AND a.state='succeeded'
		JOIN turns tr ON tr.id=a.turn_id AND tr.task_id=p.id AND tr.state='succeeded'
		LEFT JOIN messages msg ON msg.id=tr.reply_message_id AND msg.sender_id=tr.member_id AND msg.source_kind='member' AND msg.background=0
		LEFT JOIN task_owner_reports report ON report.seq=(SELECT max(s.seq) FROM task_owner_reports s
			WHERE s.task_id=p.id AND s.assignment_id=a.assignment_id AND s.author_attempt_id=a.id AND s.outcome='completed')
		WHERE e.project_id=? AND e.channel_id=? AND e.task_id=? ORDER BY p.created_at,p.id`, scope.ProjectID, scope.ChannelID, id)
}

func (r repository) StartedDependents(scope domain.Scope, id, attempt domain.ID) ([]domain.ID, error) {
	return readList(r, func(row scanner) (child domain.ID, err error) {
		err = row.Scan(&child)
		return
	}, `WITH RECURSIVE downstream(id) AS (
		SELECT task_id FROM task_dependencies WHERE project_id=? AND channel_id=? AND prerequisite_id=? AND consumed_attempt_id=?
		UNION
		SELECT e.task_id FROM downstream d JOIN task_dependencies e ON e.prerequisite_id=d.id
		WHERE e.consumed_attempt_id IS NOT NULL)
		SELECT id FROM downstream ORDER BY id`, scope.ProjectID, scope.ChannelID, id, attempt)
}

func (r repository) RestoreCancelledTask(task domain.Task) (domain.Mandate, error) {
	prior, err := readOne(r, scanMandate, mandateSelect+` WHERE project_id=? AND channel_id=? AND task_id=? AND status='revoked'
		AND revoked_at=? AND task_revision_at_admission=? AND assignee_member_id=? ORDER BY authority_generation DESC LIMIT 1`,
		task.ProjectID, task.ChannelID, task.ID, optionalTime(task.CancelledAt), task.Revision, task.AssigneeMemberID)
	if err != nil {
		return prior, err
	}
	err = r.change(`UPDATE tasks SET status='open',active_attempt_id=NULL,cancelled_at=NULL,cancel_reason=''
		WHERE id=? AND project_id=? AND channel_id=? AND status='cancelled' AND cancelled_at=?`,
		domain.PreconditionFailed, task.ID, task.ProjectID, task.ChannelID, optionalTime(task.CancelledAt))
	return prior, err
}

func (r repository) RestorePendingTaskInputs(prior domain.Mandate, next domain.Assignment) ([]domain.ID, error) {
	return readList(r, func(row scanner) (id domain.ID, err error) {
		err = row.Scan(&id)
		return
	}, `UPDATE task_work_inputs SET mandate_id=?,assignment_id=?
		WHERE project_id=? AND channel_id=? AND task_id=? AND task_revision=? AND worker_member_id=?
		AND mandate_id=? AND status='pending' AND consumed_at IS NULL AND consumed_turn_id IS NULL AND consumed_attempt_id IS NULL
		AND EXISTS(SELECT 1 FROM assignments a WHERE a.id=task_work_inputs.assignment_id
			AND a.mandate_id=task_work_inputs.mandate_id AND a.status='cancelled')
		RETURNING id`, next.MandateID, next.ID, prior.ProjectID, prior.ChannelID, prior.TaskID, prior.TaskRevision, next.MemberID, prior.ID)
}
