package store

import "agentworkspace/internal/domain"

func (r repository) WorktreeContinuationMatches(w domain.Wakeup, previous domain.Attempt) (bool, error) {
	return readOne(r, func(row scanner) (matches bool, err error) {
		err = row.Scan(&matches)
		return
	}, `WITH RECURSIVE sources(id) AS (
		SELECT ?1
		UNION
		SELECT e.payload_json->>'continued_from' FROM sources s
		CROSS JOIN audit_events e INDEXED BY idx_audit_events_entity ON e.entity_type='worktree' AND e.entity_id=s.id AND e.event_type='worktree_answer_source'
		WHERE e.project_id=?2 AND e.channel_id=?3 AND e.actor_id=?4 AND e.payload_json->>'continued_from' IS NOT NULL
	), owners AS (
		SELECT id,turn_id FROM attempts WHERE id IN sources AND task_id=?5 AND assignment_id=?6
			AND task_revision=?7 AND (state='succeeded' OR (state='aborted' AND EXISTS (
				SELECT 1 FROM task_executor_switches x WHERE x.assignment_id=?6 AND x.attempt_id=attempts.id AND x.turn_id=attempts.turn_id
					AND x.status IN ('ready','applied'))))
	)
	SELECT EXISTS(SELECT 1 FROM wakeups w
		JOIN deliveries v ON v.id=w.delivery_id AND v.project_id=w.project_id AND v.channel_id=w.channel_id AND v.recipient_member_id=w.member_id
		JOIN messages m ON m.id=v.message_id AND m.project_id=v.project_id AND m.channel_id=v.channel_id
		JOIN assignments a ON a.id=w.assignment_id AND a.task_id=w.task_id AND a.worker_member_id=w.member_id AND a.status='active'
		JOIN mandates g ON g.id=a.mandate_id AND g.task_id=w.task_id AND g.status='active'
		WHERE w.project_id=?2 AND w.channel_id=?3 AND w.member_id=?4 AND w.task_id=?5 AND w.assignment_id=?6
			AND w.id=?8 AND w.delivery_id=?9 AND w.attempt_id=?10 AND w.state='claimed'
			AND NOT EXISTS(SELECT 1 FROM task_executor_switches x WHERE x.assignment_id=w.assignment_id AND x.wakeup_id=w.id
				AND (x.attempt_id<>?1 OR x.mandate_id<>g.id OR x.authority_generation<>g.authority_generation OR x.task_revision<>?7
					OR x.status NOT IN ('ready','applied') OR x.delivery_id<>w.delivery_id))
			AND (w.assignment_id=?12 OR (w.reason='task_input' AND EXISTS(
				SELECT 1 FROM audit_events e INDEXED BY idx_audit_events_entity
				JOIN assignments prior ON prior.id=?12 AND prior.task_id=w.task_id AND prior.status='completed'
				WHERE e.entity_type='task' AND e.entity_id=w.task_id AND e.event_type='task_reopened'
					AND e.project_id=w.project_id AND e.channel_id=w.channel_id AND e.actor_id='user'
					AND e.payload_json->>'previous_attempt_id'=?1 AND e.payload_json->>'previous_owner'=prior.worker_member_id
					AND e.payload_json->>'owner'=w.member_id AND e.payload_json->>'assignment_id'=w.assignment_id)))
			AND (
			(w.reason='decision_answer' AND m.sender_id='user' AND m.source_kind='local_user_policy' AND m.task_id=w.task_id AND EXISTS(
				SELECT 1 FROM decisions d
				JOIN messages q ON q.id=d.source_message_id AND q.sender_id=d.author_member_id AND q.task_id=d.task_id
				JOIN owners t ON t.turn_id=d.author_turn_id
				WHERE d.answer_reply_message_id=m.id AND d.project_id=m.project_id AND d.channel_id=m.channel_id
				AND d.source_message_id=m.reply_to_message_id AND q.source_kind='member' AND d.task_id=w.task_id
				AND d.kind='decision' AND d.relay='task_owner' AND d.status='answered' AND d.answer_actor_id='user'
				AND COALESCE(d.question_json->>'action','')='' AND d.assignment_id=a.id AND d.task_revision=?7
				AND d.owner_member_id=w.member_id AND d.author_member_id=d.owner_member_id
				AND d.mandate_id=g.id AND d.authority_generation=g.authority_generation))
			OR (w.reason='start_attempt' AND m.sender_id='user' AND m.source_kind='local_user_policy' AND m.task_id=w.task_id AND EXISTS(
				SELECT 1 FROM audit_events e INDEXED BY idx_audit_events_entity
				JOIN attempts f ON f.id=e.payload_json->>'retry_of' AND f.state='not_started' AND f.assignment_id=a.id
					AND f.task_id=w.task_id AND f.task_revision=?7 AND f.project_id=w.project_id AND f.channel_id=w.channel_id
				JOIN audit_events prior INDEXED BY idx_audit_events_entity ON prior.entity_type='worktree' AND prior.entity_id=f.id
					AND prior.event_type='worktree_answer_source' AND prior.actor_id=w.member_id AND prior.payload_json->>'continued_from'=?1
					AND prior.project_id=w.project_id AND prior.channel_id=w.channel_id
				WHERE e.entity_type='worktree' AND e.entity_id=w.attempt_id AND e.event_type='worktree_sync_retry' AND e.actor_id='user'
					AND e.project_id=w.project_id AND e.channel_id=w.channel_id AND e.payload_json->>'continued_from'=?1
					AND e.payload_json->>'notice_id'=m.id AND e.payload_json->>'mandate_id'=g.id
					AND e.payload_json->>'authority_generation'=g.authority_generation
					AND EXISTS(SELECT 1 FROM worktree_syncs s WHERE s.attempt_id=?1 AND s.status='current')))
			OR (w.reason='execution_switch' AND m.sender_id='platform' AND m.source_kind='platform' AND m.task_id=w.task_id AND EXISTS(
				SELECT 1 FROM task_executor_switches x WHERE x.assignment_id=w.assignment_id AND x.attempt_id=?1 AND x.wakeup_id=w.id
				AND x.delivery_id=w.delivery_id AND x.mandate_id=g.id AND x.authority_generation=g.authority_generation AND x.status IN ('ready','applied')))
			OR (w.reason='task_resume' AND m.sender_id='platform' AND m.source_kind='platform' AND m.task_id=w.task_id AND EXISTS(
				SELECT 1 FROM audit_events e WHERE e.entity_type='task_pause' AND e.entity_id=w.task_id AND e.event_type='resumed'
				AND e.project_id=w.project_id AND e.channel_id=w.channel_id AND e.payload_json->>'notice_id'=m.id
				AND e.payload_json->>'assignment_id'=w.assignment_id))
			OR (w.reason='task_input' AND m.sender_id='user' AND m.source_kind='local_user_chat' AND EXISTS(
				SELECT 1 FROM task_work_inputs i WHERE i.source_message_id=m.id AND i.project_id=w.project_id AND i.channel_id=w.channel_id
				AND i.task_id=w.task_id AND i.assignment_id=a.id AND i.task_revision=?7 AND i.mandate_id=g.id
				AND i.worker_member_id=w.member_id AND i.status='pending'))
			OR (w.reason='delegation_report' AND m.sender_id='platform' AND m.source_kind='platform' AND m.task_id=w.task_id AND EXISTS(
				SELECT 1 FROM task_work_delegations d JOIN owners t ON t.id=d.author_attempt_id AND t.turn_id=d.author_turn_id
				WHERE d.project_id=w.project_id AND d.channel_id=w.channel_id AND d.task_id=w.task_id
				AND d.assignment_id=a.id AND d.task_revision=?7 AND d.mandate_id=g.id AND d.authority_generation=g.authority_generation
				AND d.parent_delegation_id IS NULL AND d.owner_member_id=w.member_id AND w.id IN (?11||d.author_turn_id,?13||d.author_turn_id)))
		))`, previous.ID, w.ProjectID, w.ChannelID, w.MemberID, w.TaskID, w.AssignmentID, previous.TaskRevision,
		w.ID, w.DeliveryID, w.AttemptID, domain.DelegationBatchIDPrefix, previous.AssignmentID, domain.DelegationInterimIDPrefix)
}

func (r repository) InterruptedWorktreeSource(a domain.Attempt) (domain.ID, error) {
	return readOne(r, func(row scanner) (id domain.ID, err error) {
		err = row.Scan(&id)
		return
	}, `SELECT COALESCE((SELECT payload_json->>'continued_from' FROM audit_events INDEXED BY idx_audit_events_entity
		WHERE entity_type='worktree' AND entity_id=? AND project_id=? AND channel_id=? AND (event_type='worktree_answer_source' OR (event_type='worktree_sync_retry' AND actor_id='user'))
		ORDER BY seq DESC LIMIT 1),'')`, a.ID, a.ProjectID, a.ChannelID)
}
