package store

import (
	"errors"

	"agentworkspace/internal/domain"
)

const executorSwitchSchema = `
CREATE TABLE IF NOT EXISTS task_executor_switches (
	seq INTEGER PRIMARY KEY,
	id TEXT NOT NULL UNIQUE,
	project_id TEXT NOT NULL,
	channel_id TEXT NOT NULL,
	task_id TEXT NOT NULL,
	task_revision INTEGER NOT NULL,
	assignment_id TEXT NOT NULL,
	mandate_id TEXT NOT NULL,
	authority_generation INTEGER NOT NULL,
	member_id TEXT NOT NULL,
	turn_id TEXT NOT NULL,
	attempt_id TEXT NOT NULL,
	target TEXT NOT NULL CHECK(json_valid(target)),
	binding TEXT NOT NULL CHECK(json_valid(binding)),
	status TEXT NOT NULL CHECK(status IN ('waiting','stopping','cancelled','ready','applied','failed')),
	delivery_id TEXT NOT NULL DEFAULT '',
	wakeup_id TEXT NOT NULL DEFAULT '',
	FOREIGN KEY(assignment_id,task_id,project_id,channel_id,member_id)
		REFERENCES assignments(id,task_id,project_id,channel_id,worker_member_id) ON DELETE CASCADE,
	FOREIGN KEY(turn_id,project_id,channel_id,member_id) REFERENCES turns(id,project_id,channel_id,member_id) ON DELETE CASCADE,
	FOREIGN KEY(attempt_id,task_id,project_id,channel_id,task_revision)
		REFERENCES attempts(id,task_id,project_id,channel_id,task_revision) ON DELETE CASCADE
) STRICT;
CREATE UNIQUE INDEX IF NOT EXISTS idx_pending_switch ON task_executor_switches(assignment_id) WHERE status IN ('waiting','stopping','ready');
CREATE INDEX IF NOT EXISTS idx_executor_switch ON task_executor_switches(assignment_id,seq);
CREATE UNIQUE INDEX IF NOT EXISTS idx_switch_target ON task_executor_switches(wakeup_id) WHERE wakeup_id<>'';
`

func (r repository) CurrentExecutorSwitch(assignment domain.ID) (domain.TaskExecutorSwitch, error) {
	x, err := readOne(r, func(row scanner) (x domain.TaskExecutorSwitch, err error) {
		err = row.Scan(&x.ID, &x.ProjectID, &x.ChannelID, &x.TaskID, &x.TaskRevision, &x.AssignmentID, &x.MandateID, &x.AuthorityGeneration,
			&x.MemberID, &x.TurnID, &x.AttemptID, jsonInto(&x.Target), jsonInto(&x.Binding), &x.Status, &x.DeliveryID, &x.WakeupID)
		return
	}, `SELECT id,project_id,channel_id,task_id,task_revision,assignment_id,mandate_id,authority_generation,
	member_id,turn_id,attempt_id,target,binding,status,delivery_id,wakeup_id
	FROM task_executor_switches WHERE assignment_id=? AND status NOT IN ('cancelled','failed') ORDER BY seq DESC LIMIT 1`, assignment)
	if errors.Is(err, domain.NotFound) {
		return domain.TaskExecutorSwitch{}, nil
	}
	return x, err
}

func (r repository) SaveExecutorSwitch(x domain.TaskExecutorSwitch, prior domain.ExecutorSwitchStatus) error {
	if prior == "" {
		return r.exec(`INSERT INTO task_executor_switches(id,project_id,channel_id,task_id,task_revision,assignment_id,mandate_id,authority_generation,
			member_id,turn_id,attempt_id,target,binding,status) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			x.ID, x.ProjectID, x.ChannelID, x.TaskID, x.TaskRevision, x.AssignmentID, x.MandateID, x.AuthorityGeneration,
			x.MemberID, x.TurnID, x.AttemptID, asJSON(x.Target), asJSON(x.Binding), x.Status)
	}
	return r.change(`UPDATE task_executor_switches SET status=?,delivery_id=?,wakeup_id=?
		WHERE id=? AND turn_id=? AND attempt_id=? AND assignment_id=? AND status=?`, domain.Conflict,
		x.Status, x.DeliveryID, x.WakeupID, x.ID, x.TurnID, x.AttemptID, x.AssignmentID, prior)
}

func (r repository) ExecutorSwitchInputPending(x domain.TaskExecutorSwitch) (bool, error) {
	return readOne(r, scanBool, `SELECT EXISTS(SELECT 1 FROM wakeups w WHERE w.project_id=?1 AND w.channel_id=?2
		AND w.task_id=?3 AND w.assignment_id=?4 AND w.member_id=?5 AND w.state='pending'
		AND w.reason IN ('task_input','decision_answer','delegation_report','task_resume'))
		OR EXISTS(SELECT 1 `+decisionFrom+` WHERE d.project_id=?1 AND d.channel_id=?2 AND d.task_id=?3
			AND d.assignment_id=?4 AND d.owner_member_id=?5 AND `+pendingDecisionFilter+`)`,
		x.ProjectID, x.ChannelID, x.TaskID, x.AssignmentID, x.MemberID, nowUTC())
}

func (r repository) ExecutorSwitchMatches(x domain.TaskExecutorSwitch, w domain.Wakeup) (bool, error) {
	return readOne(r, scanBool, `SELECT EXISTS(
		SELECT 1 FROM task_executor_switches x
		JOIN turns t ON t.id=x.turn_id AND t.member_id=x.member_id AND t.task_id=x.task_id
		JOIN attempts a ON a.id=x.attempt_id AND a.turn_id=t.id AND a.task_id=t.task_id AND a.assignment_id=x.assignment_id AND a.task_revision=x.task_revision
		JOIN wakeups prior ON prior.id=t.wakeup_id AND prior.attempt_id=a.id AND prior.delivery_id=t.delivery_id AND prior.state='settled'
		JOIN assignments g ON g.id=x.assignment_id AND g.mandate_id=x.mandate_id AND g.status='active'
		JOIN mandates m ON m.id=x.mandate_id AND m.task_id=x.task_id AND m.authority_generation=x.authority_generation AND m.status='active'
		JOIN wakeups w ON w.id=x.wakeup_id AND w.assignment_id=x.assignment_id AND w.task_id=x.task_id AND w.member_id=x.member_id
		JOIN attempts b ON b.id=w.attempt_id AND b.assignment_id=g.id AND b.task_revision=x.task_revision
		JOIN turns n ON n.id=b.turn_id AND n.wakeup_id=w.id AND n.member_id=x.member_id AND n.task_id=x.task_id
		JOIN turn_routes rt ON rt.turn_id=n.id AND rt.provider_id=x.target->>'provider_id' AND rt.model=COALESCE(x.target->>'model','')
			AND rt.thinking_level=COALESCE(x.target->>'thinking_level','') AND rt.account_id=x.binding->>'AccountID' AND rt.account_revision=x.binding->>'AccountRevision'
		WHERE x.id=? AND x.turn_id=? AND x.attempt_id=? AND x.project_id=? AND x.channel_id=? AND x.status IN ('ready','applied')
			AND w.id=? AND w.delivery_id=? AND w.delivery_id=x.delivery_id AND w.attempt_id=? AND w.state='claimed'
			AND t.state=a.state AND t.accepted_at IS NOT NULL AND t.receipt_json->>'state'=t.state AND t.receipt_json->>'finished_at' IS NOT NULL
			AND (t.state='succeeded' OR (t.state='aborted' AND t.cancel_requested_at IS NOT NULL AND a.cancel_requested_at IS NOT NULL))
			AND NOT EXISTS(SELECT 1 FROM resource_claims c WHERE c.turn_id=t.id)
	)`, x.ID, x.TurnID, x.AttemptID, w.ProjectID, w.ChannelID, w.ID, w.DeliveryID, w.AttemptID)
}

func (r repository) ExecutorSwitchOwner(task domain.TaskDetails, turn domain.ID) (bool, error) {
	if task.Assignment == nil || task.Mandate == nil || task.Status != domain.TaskOpen || task.PauseState != "" || turn == "" {
		return false, nil
	}
	return readOne(r, scanBool, `SELECT EXISTS(
		SELECT 1 FROM task_executor_switches x JOIN turns t ON t.id=x.turn_id AND t.member_id=x.member_id AND t.task_id=x.task_id
		WHERE x.assignment_id=? AND x.task_id=? AND x.task_revision=? AND x.mandate_id=? AND x.authority_generation=?
			AND x.turn_id=? AND x.status IN ('stopping','ready','applied') AND t.cancel_requested_at IS NOT NULL
			AND t.state IN ('cancel_requested','aborted','succeeded'))`,
		task.Assignment.ID, task.ID, task.Revision, task.Mandate.ID, task.Mandate.AuthorityGeneration, turn)
}

func (r repository) NativeReplyOutstanding(turn domain.ID) (bool, error) {
	return readOne(r, scanBool, `SELECT EXISTS(SELECT 1 FROM decisions d WHERE d.author_turn_id=?
		AND d.question_json->>'action'='native_reply' AND ((d.status='open' AND (d.expires_at IS NULL OR d.expires_at>?))
		OR (d.status='answered' AND `+nativeAnswerProgress+`<>'resumed')))`, turn, nowUTC())
}

func (r repository) RetryExecutorSwitch(x domain.TaskExecutorSwitch, failed domain.ID, next domain.Attempt) error {
	return r.change(`UPDATE wakeups SET state='pending',retry_of_turn_id=(SELECT turn_id FROM attempts WHERE id=?1),
		attempt_id=?2,use_worktree=0,worktree_base_commit='',updated_at=?3
		WHERE id=?4 AND delivery_id=?5 AND assignment_id=?6 AND task_id=?7 AND member_id=?8 AND state='settled' AND attempt_id=?1
		AND EXISTS(SELECT 1 FROM attempts a JOIN turns t ON t.id=a.turn_id AND t.task_id=a.task_id AND t.wakeup_id=?4
			JOIN deliveries d ON d.id=t.delivery_id AND d.id=?5 AND d.state='queued'
			WHERE a.id=?1 AND a.assignment_id=?6 AND a.task_revision=?9 AND t.state='not_started' AND a.state=t.state
				AND t.accepted_at IS NULL AND t.cancel_requested_at IS NULL AND NOT EXISTS(SELECT 1 FROM resource_claims c WHERE c.turn_id=t.id))
		AND EXISTS(SELECT 1 FROM task_executor_switches x WHERE x.id=?10 AND x.wakeup_id=?4 AND x.delivery_id=?5 AND x.status='ready')`,
		domain.PreconditionFailed, failed, next.ID, stamp(next.CreatedAt), x.WakeupID, x.DeliveryID, x.AssignmentID, x.TaskID, x.MemberID, x.TaskRevision, x.ID)
}

func (r repository) ExecutorSwitchRetry(a domain.Attempt, w domain.Wakeup) (bool, error) {
	return readOne(r, scanBool, `SELECT EXISTS(
		SELECT 1 FROM task_executor_switches x JOIN turns prior ON prior.wakeup_id=x.wakeup_id AND prior.delivery_id=x.delivery_id
		WHERE x.assignment_id=? AND x.task_id=? AND x.task_revision=? AND x.wakeup_id=? AND x.delivery_id=? AND x.member_id=?
		AND x.status='applied' AND prior.state='not_started' AND prior.accepted_at IS NULL AND prior.cancel_requested_at IS NULL
		AND prior.created_at<=?)`, a.AssignmentID, a.TaskID, a.TaskRevision, w.ID, w.DeliveryID, w.MemberID, stamp(a.CreatedAt))
}
