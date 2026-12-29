package store

import "agentworkspace/internal/domain"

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

func (r repository) InterruptedByPause(a domain.Attempt) (bool, error) {
	if a.TurnID == "" || a.CancelRequestedAt == nil {
		return false, nil
	}
	if a.State == domain.RunAbortedAfterCrash && a.Worktree == nil {
		return readOne(r, scanBool, `SELECT EXISTS(SELECT 1 FROM audit_events e
			WHERE e.project_id=?1 AND e.channel_id=?2 AND e.entity_type='task_pause' AND e.entity_id=?3
			AND e.event_type='pause_requested' AND e.payload_json->>'assignment_id'=?4
			AND e.seq=(SELECT MAX(seq) FROM audit_events WHERE entity_type='task_pause' AND entity_id=?3)
			AND (e.payload_json->>'interrupted_turn_id'=?5 OR
				(json_type(e.payload_json,'$.interrupted_turn_id') IS NULL AND e.created_at BETWEEN ?6 AND ?7))
			AND EXISTS(SELECT 1 FROM audit_events x WHERE x.project_id=?1 AND x.channel_id=?2
				AND x.entity_type='turn' AND x.entity_id=?5 AND x.event_type='execution_reconciled' AND x.seq>e.seq))`,
			a.ProjectID, a.ChannelID, a.TaskID, a.AssignmentID, a.TurnID, stamp(a.CreatedAt), stamp(*a.CancelRequestedAt))
	}
	return readOne(r, func(row scanner) (paused bool, err error) {
		err = row.Scan(&paused)
		return
	}, `SELECT EXISTS(SELECT 1 FROM audit_events WHERE entity_type='task_pause' AND entity_id=?
		AND project_id=? AND channel_id=? AND event_type='pause_requested'
		AND payload_json->>'assignment_id'=? AND payload_json->>'interrupted_turn_id'=?)`,
		a.TaskID, a.ProjectID, a.ChannelID, a.AssignmentID, a.TurnID)
}

func (r repository) TaskWorkPending(a domain.Attempt) (bool, error) {
	return readOne(r, func(row scanner) (pending bool, err error) {
		err = row.Scan(&pending)
		return
	}, `SELECT EXISTS(SELECT 1 FROM turns WHERE task_id=?1 AND state IN `+activeRunStates+`)
		OR EXISTS(SELECT 1 FROM message_steers s JOIN turns t ON t.id=s.turn_id
 WHERE t.task_id=?1 AND s.project_id=?2 AND s.channel_id=?3 AND s.state IN ('pending','sending'))
 OR EXISTS(SELECT 1 FROM task_executor_switches x WHERE x.assignment_id=?4 AND x.turn_id=?6 AND x.status IN ('waiting','stopping','ready','failed'))
 OR EXISTS(SELECT 1 FROM attempts WHERE task_id=?1 AND state IN `+activeRunStates+`)
		OR EXISTS(SELECT 1 FROM resource_claims c JOIN turns t ON t.id=c.turn_id WHERE t.task_id=?1)
		OR EXISTS(SELECT 1 FROM wakeups WHERE task_id=?1 AND assignment_id=?4 AND state IN ('pending','claimed'))
		OR EXISTS(SELECT 1 FROM channel_dispatch_intents WHERE state='pending' AND project_id=?2 AND channel_id=?3
			AND COALESCE(NULLIF(input_json->>'subarea_id',''),input_json->>'task_id')=?1)
		OR EXISTS(SELECT 1 FROM task_work_inputs i WHERE task_id=?1 AND assignment_id=?4 AND task_revision=?5 AND status='pending'
   AND NOT EXISTS(SELECT 1 FROM artifact_feedback_groups g JOIN deliveries d ON d.message_id=g.message_id AND d.recipient_member_id=g.member_id
    JOIN wakeups w ON w.delivery_id=d.id AND w.task_id=i.task_id AND w.assignment_id=i.assignment_id
    WHERE g.message_id=i.source_message_id AND w.state='suppressed' AND d.state='queued'
    AND NOT EXISTS(SELECT 1 FROM artifact_notes n WHERE n.message_id=g.message_id AND n.state='submitted')))
		OR EXISTS(SELECT 1 `+taskDiscussionWakes+` WHERE a.task_id=?1 AND a.project_id=?2 AND a.channel_id=?3
			AND a.assignment_id=?4 AND a.task_revision=?5 AND w.state IN ('pending','claimed'))
		OR EXISTS(SELECT 1 FROM decisions d WHERE d.author_turn_id=?6 AND d.task_id=?1 AND d.status='answered'
			AND d.question_json->>'action'='native_reply' AND `+nativeAnswerProgress+`<>'resumed')
		OR EXISTS(SELECT 1 `+decisionFrom+` WHERE d.project_id=?2 AND d.channel_id=?3 AND d.task_id=?1
			AND `+pendingDecisionFilter+`)`,
		a.TaskID, a.ProjectID, a.ChannelID, a.AssignmentID, a.TaskRevision, a.TurnID, nowUTC())
}
