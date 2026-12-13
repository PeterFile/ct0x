package store

const answerProgress = `COALESCE((
	SELECT CASE WHEN (t.state='succeeded' AND t.receipt_json<>'')
		OR EXISTS(SELECT 1 FROM audit_events e WHERE e.entity_type='turn' AND e.entity_id=t.id
			AND e.event_type='run_message' AND e.actor_id=t.member_id AND e.project_id=t.project_id AND e.channel_id=t.channel_id)
		OR EXISTS(SELECT 1 FROM workspace_operations op WHERE op.turn_id=t.id AND op.member_id=t.member_id
			AND op.assignment_id=w.assignment_id AND op.outcome='done')
		THEN 'resumed' ELSE 'received' END
	FROM wakeups w JOIN deliveries v ON v.id=w.delivery_id
	JOIN turn_wakeups tw ON tw.wakeup_id=w.id JOIN turns t ON t.id=tw.turn_id
	WHERE w.id IN (
		SELECT work.id FROM deliveries sent JOIN wakeups work ON work.delivery_id=sent.id
		WHERE sent.message_id=d.answer_reply_message_id AND work.task_id IS d.task_id
			AND ((work.reason='decision_answer' AND work.member_id=d.owner_member_id AND work.assignment_id IS d.assignment_id)
			  OR (work.reason='authorized_work' AND d.question_json->>'action'='handover_task'))
		UNION ALL
		SELECT work.id FROM mandates m JOIN assignments a ON a.task_id=m.task_id AND a.mandate_id=m.id
		JOIN wakeups work ON work.assignment_id=a.id AND work.task_id=m.task_id AND work.member_id=a.worker_member_id
		WHERE d.question_json->>'action'='authorize_work' AND work.reason='authorized_work'
			AND m.authority_generation=1 AND m.origin_message_id=d.answer_reply_message_id
			AND (d.task_id IS NULL OR d.task_id=m.task_id)
	)
	AND w.project_id=d.project_id AND w.channel_id=d.channel_id
	AND t.member_id=w.member_id AND t.task_id IS w.task_id
	AND v.state='accepted' AND t.accepted_at=v.acked_at
	ORDER BY t.created_at DESC,t.id DESC LIMIT 1
), 'saved')`
