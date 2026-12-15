package store

import "agentworkspace/internal/domain"

func (r repository) WorktreeAnswerMatches(w domain.Wakeup, previous domain.Attempt) (bool, error) {
	return readOne(r, func(row scanner) (matches bool, err error) {
		err = row.Scan(&matches)
		return
	}, `WITH RECURSIVE sources(id) AS (
		SELECT ?
		UNION
		SELECT e.payload_json->>'continued_from' FROM sources s
		CROSS JOIN audit_events e INDEXED BY idx_audit_events_entity ON e.entity_type='worktree' AND e.entity_id=s.id AND e.event_type='worktree_answer_source'
		WHERE e.project_id=? AND e.channel_id=? AND e.actor_id=? AND e.payload_json->>'continued_from' IS NOT NULL
	)
	SELECT EXISTS(SELECT 1 FROM deliveries v
		JOIN messages m ON m.id=v.message_id AND m.project_id=v.project_id AND m.channel_id=v.channel_id
		JOIN decisions d ON d.answer_reply_message_id=m.id AND d.project_id=m.project_id AND d.channel_id=m.channel_id
			AND d.task_id=m.task_id AND d.source_message_id=m.reply_to_message_id
		JOIN messages q ON q.id=d.source_message_id AND q.sender_id=d.author_member_id AND q.task_id=d.task_id
		JOIN assignments a ON a.id=d.assignment_id AND a.task_id=d.task_id AND a.mandate_id=d.mandate_id
		JOIN mandates g ON g.id=a.mandate_id AND g.authority_generation=d.authority_generation
		JOIN attempts t ON t.turn_id=d.author_turn_id AND t.task_id=d.task_id AND t.assignment_id=d.assignment_id
			AND t.task_revision=d.task_revision AND t.state='succeeded' AND (t.id=? OR t.id IN sources)
		WHERE v.id=? AND v.project_id=? AND v.channel_id=? AND v.recipient_member_id=?
		AND m.sender_id='user' AND m.source_kind='local_user_policy' AND q.source_kind='member'
		AND d.kind='decision' AND d.relay='task_owner' AND d.status='answered' AND d.answer_actor_id='user'
		AND COALESCE(d.question_json->>'action','')='' AND d.task_id=? AND d.assignment_id=? AND d.task_revision=?
		AND d.owner_member_id=v.recipient_member_id AND d.author_member_id=d.owner_member_id
		AND a.worker_member_id=d.owner_member_id AND a.status='active' AND g.status='active')`,
		previous.ID, w.ProjectID, w.ChannelID, w.MemberID, previous.ID, w.DeliveryID, w.ProjectID, w.ChannelID, w.MemberID, w.TaskID, w.AssignmentID, previous.TaskRevision)
}

func (r repository) InterruptedAnswerWorktree(a domain.Attempt) (domain.ID, error) {
	return readOne(r, func(row scanner) (id domain.ID, err error) {
		err = row.Scan(&id)
		return
	}, `SELECT COALESCE((SELECT payload_json->>'continued_from' FROM audit_events INDEXED BY idx_audit_events_entity
		WHERE entity_type='worktree' AND entity_id=? AND project_id=? AND channel_id=? AND event_type='worktree_answer_source'
		ORDER BY seq DESC LIMIT 1),'')`, a.ID, a.ProjectID, a.ChannelID)
}
