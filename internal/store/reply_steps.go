package store

import "agentworkspace/internal/domain"

const replyStepIndexes = `CREATE INDEX IF NOT EXISTS idx_turns_reply ON turns(reply_message_id) WHERE reply_message_id<>'';
	CREATE INDEX IF NOT EXISTS idx_audit_run_message ON audit_events(json_extract(payload_json,'$.message_id'))
	WHERE event_type='run_message' AND entity_type='turn'`

func (r repository) attachReplySteps(scope domain.Scope, items []domain.Message) error {
	var ids []domain.ID
	messages := make(map[domain.ID]*domain.Message)
	for i := range items {
		if m := &items[i]; m.SourceKind == domain.SourceMember {
			ids = append(ids, m.ID)
			messages[m.ID] = m
		}
	}
	if len(ids) == 0 {
		return nil
	}
	type result struct {
		message, member domain.ID
		steps           domain.ReplySteps
	}
	rows, err := readList(r, func(row scanner) (v result, err error) {
		err = row.Scan(&v.message, &v.member, &v.steps.TurnID, &v.steps.State, &v.steps.Count, &v.steps.Failed, &v.steps.Uncertain, &v.steps.Cropped)
		return
	}, `WITH requested AS (SELECT value AS id FROM json_each(?)),
	linked AS (
		SELECT m.id AS message_id,t.id AS turn_id FROM requested m
		CROSS JOIN turns t ON t.reply_message_id=m.id WHERE t.reply_message_id<>''
		UNION ALL
		SELECT m.id,a.entity_id FROM requested m CROSS JOIN audit_events a ON json_extract(a.payload_json,'$.message_id')=m.id
		JOIN turns t ON t.id=a.entity_id AND t.project_id=a.project_id AND t.channel_id=a.channel_id AND t.member_id=a.actor_id
		WHERE a.event_type='run_message' AND a.entity_type='turn' AND t.reply_message_id=''
		AND NOT EXISTS(SELECT 1 FROM audit_events n WHERE n.entity_type='turn' AND n.entity_id=t.id AND n.seq>a.seq
			AND n.project_id=t.project_id AND n.channel_id=t.channel_id AND n.actor_id=t.member_id AND n.event_type='run_message')
	)
	SELECT l.message_id,t.member_id,t.id,t.state,count(*),count(*) FILTER (WHERE tool.value->>'state'='failed'),
		count(*) FILTER (WHERE tool.value->>'state' IN ('pending','running')),COALESCE(t.receipt_json->>'tools_cropped',0)
	FROM linked l CROSS JOIN turns t ON t.id=l.turn_id
	CROSS JOIN wakeups w ON w.id=t.wakeup_id CROSS JOIN json_each(NULLIF(t.receipt_json,''),'$.tools') tool
	WHERE t.project_id=? AND t.channel_id=? AND `+activeQueueScope("t")+` AND `+traceGrantAccess+`
	GROUP BY l.message_id,t.id`, jsonArray(ids), scope.ProjectID, scope.ChannelID)
	for _, row := range rows {
		if m := messages[row.message]; m != nil && m.SenderID == row.member {
			m.ReplySteps = &row.steps
		}
	}
	return err
}
