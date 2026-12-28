package store

import (
	"time"

	"agentworkspace/internal/domain"
)

const deadLetterSchema = `CREATE TABLE IF NOT EXISTS delivery_recovery_actions (
	id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL,
	channel_id TEXT NOT NULL,
	message_id TEXT NOT NULL,
	stage TEXT NOT NULL CHECK(stage IN ('route','delivery','recovery')),
	reason TEXT NOT NULL,
	failed_at TEXT NOT NULL,
	recipients TEXT NOT NULL CHECK(json_valid(recipients)),
	delivery_id TEXT NOT NULL,
	turn_id TEXT NOT NULL,
	state TEXT NOT NULL CHECK(state IN ('archived','replayed')),
	targets TEXT NOT NULL CHECK(json_valid(targets)),
	created_at TEXT NOT NULL,
	FOREIGN KEY(message_id,project_id,channel_id) REFERENCES messages(id,project_id,channel_id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_delivery_recovery_message ON delivery_recovery_actions(project_id,channel_id,message_id,created_at);`

const routeRecipients = `CASE
	WHEN json_array_length(i.input_json,'$.recipient_member_ids')>0 THEN i.input_json->'$.recipient_member_ids'
	WHEN i.recipient_member_id IS NOT NULL THEN json_array(i.recipient_member_id)
	WHEN i.state='unavailable' THEN (SELECT json_group_array(o.value->>'recipient_member_id')
		FROM json_each((SELECT a.payload_json FROM audit_events a WHERE a.entity_type='message_route'
			AND a.entity_id=i.message_id AND a.project_id=i.project_id AND a.channel_id=i.channel_id
			AND a.event_type='chat_route_receipt' AND a.created_at>=COALESCE(i.completed_at,i.created_at)
			ORDER BY a.seq LIMIT 1),'$.route.delivery_outcomes') o WHERE o.value->>'recipient_member_id'<>'')
	ELSE '[]' END`

const deliveryFailureReason = `CASE
	WHEN t.state='unknown' THEN '原运行结果未知，正在等待核对'
	WHEN w.state='suppressed' THEN '投递已停止，成员未继续处理此消息'
	WHEN t.state='not_started' THEN CASE json_extract(NULLIF(t.receipt_json,''),'$.provider.outcome')
		WHEN 'model_network_failure' THEN '网络连接失败，提供方未启动'
		WHEN 'model_rate_limited' THEN '请求受限，提供方未启动'
		WHEN 'model_quota_exhausted' THEN '模型额度已用尽，提供方未启动'
		ELSE '提供方未启动，未能接收消息' END
	WHEN t.state IN ('aborted','aborted_after_crash') THEN '原运行已停止，成员未确认接收'
	WHEN t.state='failed_reconciled' THEN '中断的运行已核对，成员未确认接收'
	ELSE '原执行已结束，成员未确认接收此消息' END`

const failedRoutes = `SELECT 'route:'||i.source_id,i.message_id,'route',
	COALESCE(NULLIF(i.detail,''),'消息未能安排投递'),COALESCE(i.completed_at,i.created_at),` + routeRecipients + `,
	'','','',CASE WHEN i.source_id=(SELECT source_id FROM channel_dispatch_intents
		WHERE message_id=i.message_id AND input_json IS NOT NULL ORDER BY created_at DESC,source_id DESC LIMIT 1)
		THEN 'open' ELSE 'replayed' END
	FROM channel_dispatch_intents i WHERE i.project_id=?1 AND i.channel_id=?2 AND i.input_json IS NOT NULL AND i.state='unavailable'`

const missedRecipients = `SELECT 'recipient:'||i.source_id||':'||(o.value->>'recipient_member_id'),i.message_id,'delivery',
	COALESCE(NULLIF(o.value->>'reason',''),'未能安排收件人'),COALESCE(i.completed_at,i.created_at),
	json_array(o.value->>'recipient_member_id'),'','','','open'
	FROM (` + dispatchWithReceipt + ` AND i.project_id=?1 AND i.channel_id=?2 AND i.state IN ('routed','clarification')) i
	JOIN messages m ON m.id=i.message_id
	CROSS JOIN json_each(` + messageDeliveryOutcomes + `) o
	WHERE o.value->>'status' NOT IN ('queued','delivered','steered','collecting','awaiting_decision')
	AND NOT EXISTS (SELECT 1 FROM deliveries d WHERE d.message_id=i.message_id AND d.recipient_member_id=o.value->>'recipient_member_id')`

const missedMemberRecipients = `SELECT 'member:'||m.id||':'||(o.value->>'recipient_member_id'),m.id,'delivery',
	COALESCE(NULLIF(o.value->>'reason',''),'未能安排收件人'),m.created_at,json_array(o.value->>'recipient_member_id'),
	'',t.id,'','open'
	FROM idempotency_keys k JOIN turns t ON t.id=k.scope_id AND t.member_id=k.actor_id
	JOIN messages m ON m.id=k.result_json->>'$.message.id' AND m.sender_id=k.actor_id AND m.source_kind='member'
	CROSS JOIN json_each(k.result_json,'$.delivery_outcomes') o
	WHERE k.operation='mcp:send_message' AND t.project_id=?1 AND t.channel_id=?2 AND m.background=0
	AND o.value->>'delivery_id' IS NULL
	AND o.value->>'status' NOT IN ('queued','delivered','steered','collecting','awaiting_decision')`

const failedDeliveries = `SELECT 'wake:'||w.id||':'||w.updated_at,d.message_id,
	CASE WHEN t.state='unknown' THEN 'recovery' ELSE 'delivery' END,` + deliveryFailureReason + `,
	CASE WHEN t.state='unknown' THEN t.updated_at ELSE w.updated_at END,
	json_array(d.recipient_member_id),d.id,COALESCE(t.id,''),w.id,'open'
	FROM deliveries d JOIN wakeups w ON w.delivery_id=d.id JOIN messages m ON m.id=d.message_id
	LEFT JOIN turns t ON t.id=(SELECT t2.id FROM turn_wakeups tw JOIN turns t2 ON t2.id=tw.turn_id
		WHERE tw.wakeup_id=w.id ORDER BY t2.created_at DESC,t2.id DESC LIMIT 1)
	WHERE d.project_id=?1 AND d.channel_id=?2
	AND ((w.state IN ('settled','suppressed') AND d.state<>'accepted' AND d.acked_at IS NULL)
		OR (w.state='claimed' AND t.state='unknown'))
	AND (d.task_input=0 OR COALESCE(` + workInputState + `,'') NOT IN ('received','processed'))
	AND (w.reason IN ('message','independent_reply','discussion_invitation','discussion_reply','task_input')
		OR (w.reason='authorized_work' AND EXISTS(SELECT 1 FROM scheduled_deliveries b WHERE b.delivery_id=d.id))
		OR w.reason GLOB 'delegate_reply:?*' OR w.reason GLOB 'discussion_invitation:?*')`

const failedSteers = `SELECT 'steer:'||s.message_id||':'||s.state,s.message_id,
	CASE WHEN s.state='unknown' THEN 'recovery' ELSE 'delivery' END,
	CASE WHEN s.state='unknown' THEN '插话是否送达尚未确认' ELSE '当前运行未接受插话，未能转入队列' END,
	s.updated_at,json_array(s.member_id),'',s.turn_id,'','open'
	FROM message_steers s WHERE s.project_id=?1 AND s.channel_id=?2 AND s.state IN ('unknown','rejected')
	AND NOT EXISTS (SELECT 1 FROM deliveries d WHERE d.message_id=s.message_id)`

const deadLetterSelect = `WITH failures(id,message_id,stage,reason,failed_at,recipients,delivery_id,turn_id,wakeup_id,state) AS (
	` + failedRoutes + ` UNION ALL ` + missedRecipients + ` UNION ALL ` + missedMemberRecipients + ` UNION ALL ` + failedDeliveries + ` UNION ALL ` + failedSteers + `
), letters AS (
	SELECT f.*,'[]' AS targets FROM failures f WHERE NOT EXISTS(SELECT 1 FROM delivery_recovery_actions a WHERE a.id=f.id)
	UNION ALL
	SELECT id,message_id,stage,reason,failed_at,recipients,delivery_id,turn_id,'',state,targets
	FROM delivery_recovery_actions WHERE project_id=?1 AND channel_id=?2
)
SELECT f.id,f.stage,f.reason,f.failed_at,f.recipients,f.delivery_id,f.turn_id,f.wakeup_id,f.state,f.targets,` + messageColumns + `
	FROM letters f JOIN messages m ON m.id=f.message_id
	WHERE m.project_id=?1 AND m.channel_id=?2 AND m.background=0
	AND (m.source_kind='member' OR (m.source_kind='local_user_chat' AND m.sender_id='user')
		OR (m.source_kind='platform' AND m.sender_id='platform' AND EXISTS(
			SELECT 1 FROM scheduled_deliveries b JOIN deliveries d ON d.id=b.delivery_id
			WHERE b.delivery_id=f.delivery_id AND d.message_id=m.id)))`

func scanDeadLetter(row scanner) (d domain.DeadLetterRecord, err error) {
	d.Message, err = scanMessageFields(row, []any{&d.ID, &d.Stage, &d.Reason, when(&d.FailedAt), jsonInto(&d.RecipientMemberIDs),
		&d.DeliveryID, &d.TurnID, &d.WakeupID, &d.State, jsonInto(&d.TargetIDs)})
	return
}

func (r repository) DeadLetters(scope domain.Scope, q domain.DeadLetterQuery, ids []domain.ID) (domain.Page[domain.DeadLetterRecord], error) {
	query, args := deadLetterSelect, []any{scope.ProjectID, scope.ChannelID}
	if q.State != "all" {
		query += " AND f.state=?"
		args = append(args, q.State)
	}
	if q.Stage != "" {
		query += " AND f.stage=?"
		args = append(args, q.Stage)
	}
	if q.RecipientMemberID != "" {
		query += " AND EXISTS(SELECT 1 FROM json_each(f.recipients) WHERE value=?)"
		args = append(args, q.RecipientMemberID)
	}
	if q.Text != "" {
		query += " AND (instr(lower(m.content),lower(?))>0 OR instr(lower(f.reason),lower(?))>0)"
		args = append(args, q.Text, q.Text)
	}
	query, args = optionalFilter(query, "f.message_id", q.MessageID, args)
	if len(ids) > 0 {
		query += " AND f.id IN (SELECT value FROM json_each(?))"
		args = append(args, jsonArray(ids))
	}
	return readPage(r, scanDeadLetter, q.PageQuery, func(d domain.DeadLetterRecord) []string { return timeKey(d.FailedAt, d.ID) }, query, "f.failed_at, f.id", args...)
}

func (r repository) RecordDeadLetterAction(d domain.DeadLetter, state domain.DeadLetterState, targets []domain.ID, at time.Time) error {
	return r.exec(`INSERT INTO delivery_recovery_actions
		(id,project_id,channel_id,message_id,stage,reason,failed_at,recipients,delivery_id,turn_id,state,targets,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, d.ID, d.Message.ProjectID, d.Message.ChannelID, d.Message.ID, d.Stage, d.Reason, stamp(d.FailedAt),
		jsonArray(d.RecipientMemberIDs), d.DeliveryID, d.TurnID, state, jsonArray(targets), stamp(at))
}

const unsentDelivery = `SELECT 1 FROM wakeups w JOIN deliveries d ON d.id=w.delivery_id
		WHERE w.id=?1 AND w.project_id=?2 AND w.channel_id=?3 AND w.delivery_id=?4
		AND w.reason IN ('message','independent_reply') AND w.state IN ('settled','suppressed')
		AND d.state='queued' AND d.acked_at IS NULL AND d.task_input=0
		AND w.task_id IS NULL AND w.assignment_id IS NULL AND w.attempt_id IS NULL
		AND NOT EXISTS(SELECT 1 FROM root_budget_deliveries b WHERE b.delivery_id=d.id AND
			(b.root_message_id<>d.message_id OR b.directed<>0 OR b.delegation_depth<>0 OR b.discussion_hops<>0))
		AND NOT EXISTS(SELECT 1 FROM turn_wakeups tw JOIN turns t ON t.id=tw.turn_id WHERE tw.wakeup_id=w.id
			AND (t.state<>'not_started' OR t.accepted_at IS NOT NULL OR t.cancel_requested_at IS NOT NULL
				OR t.reply_message_id<>'' OR EXISTS(SELECT 1 FROM run_changes rc WHERE rc.turn_id=t.id)
				OR EXISTS(SELECT 1 FROM resource_claims c WHERE c.turn_id=t.id)))
		AND (w.state='suppressed' OR EXISTS (SELECT 1 FROM audit_events a
			WHERE a.entity_type='turn' AND a.entity_id=(SELECT t.id FROM turn_wakeups tw JOIN turns t ON t.id=tw.turn_id
				WHERE tw.wakeup_id=w.id ORDER BY t.created_at DESC,t.id DESC LIMIT 1)
			AND a.project_id=w.project_id AND a.channel_id=w.channel_id AND a.actor_id='platform' AND a.event_type='delivery_not_started'))`

func (r repository) UnsentDelivery(w domain.Wakeup) (bool, error) {
	return readOne(r, scanBool, `SELECT EXISTS(`+unsentDelivery+`)`, w.ID, w.ProjectID, w.ChannelID, w.DeliveryID)
}

func (r repository) RequeueDeadLetter(w domain.Wakeup, at time.Time) error {
	return r.change(`UPDATE wakeups SET state='pending',retry_of_turn_id=NULL,not_before=NULL,updated_at=?6
		WHERE id=?1 AND updated_at=?5 AND EXISTS(`+unsentDelivery+`)`, domain.PreconditionFailed,
		w.ID, w.ProjectID, w.ChannelID, w.DeliveryID, stamp(w.UpdatedAt), stamp(at))
}

func (r repository) DeadLetterHistory(scope domain.Scope, messageID domain.ID) ([]domain.DeadLetterEvent, error) {
	return readList(r, func(row scanner) (e domain.DeadLetterEvent, err error) {
		err = row.Scan(when(&e.At), &e.Detail, jsonInto(&e.RecipientMemberIDs), &e.TurnID)
		return
	}, `SELECT at,detail,recipients,turn_id FROM (
		SELECT COALESCE(i.completed_at,i.created_at) AS at,
			CASE i.state WHEN 'pending' THEN '正在安排投递' WHEN 'unavailable' THEN '安排失败'
				WHEN 'clarification' THEN '等待确认' ELSE '已安排投递' END
				||CASE WHEN i.detail='' THEN '' ELSE '。'||i.detail END
				||CASE WHEN i.attempts>1 THEN '。路由已重试' ELSE '' END AS detail,
			`+routeRecipients+` AS recipients,'' AS turn_id
		FROM channel_dispatch_intents i WHERE i.project_id=?1 AND i.channel_id=?2 AND i.message_id=?3 AND i.input_json IS NOT NULL
		UNION ALL
		SELECT created_at,CASE WHEN state='archived' THEN '已归档'
			WHEN json_array_length(targets)>0 AND targets<>recipients THEN '已改派并请求重放'
			ELSE '已请求重放' END,
			CASE WHEN json_array_length(targets)>0 THEN targets ELSE recipients END,''
		FROM delivery_recovery_actions WHERE project_id=?1 AND channel_id=?2 AND message_id=?3
		UNION ALL
		SELECT t.updated_at,CASE
			WHEN t.state='unknown' THEN '原运行结果待核对'
			WHEN t.accepted_at IS NOT NULL THEN '成员已确认接收'
			WHEN t.state IN ('starting','running','cancel_requested') THEN '正在投递，等待确认接收'
			ELSE `+deliveryFailureReason+` END,json_array(w.member_id),t.id
		FROM deliveries d JOIN wakeups w ON w.delivery_id=d.id
		JOIN turn_wakeups tw ON tw.wakeup_id=w.id JOIN turns t ON t.id=tw.turn_id
		WHERE d.project_id=?1 AND d.channel_id=?2 AND d.message_id=?3
	) ORDER BY at`, scope.ProjectID, scope.ChannelID, messageID)
}
