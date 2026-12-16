package store

import (
	"time"

	"agentworkspace/internal/domain"
)

const replyStepIndexes = `CREATE INDEX IF NOT EXISTS idx_turns_reply ON turns(reply_message_id) WHERE reply_message_id<>'';
	CREATE INDEX IF NOT EXISTS idx_audit_run_message ON audit_events(json_extract(payload_json,'$.message_id'))
	WHERE event_type='run_message' AND entity_type='turn';
	CREATE INDEX IF NOT EXISTS idx_reply_question ON decisions(source_message_id)
	WHERE kind='decision' AND author_turn_id IS NOT NULL`

const replyQuestion = `d.kind='decision' AND d.author_turn_id=t.id AND d.author_member_id=t.member_id
	AND d.owner_member_id=t.member_id AND d.project_id=t.project_id AND d.channel_id=t.channel_id
	AND d.task_id IS t.task_id AND (d.task_id IS NULL OR EXISTS (
		SELECT 1 FROM attempts a WHERE a.turn_id=t.id AND a.task_id=d.task_id AND a.task_revision=d.task_revision
		AND a.assignment_id=d.assignment_id AND a.project_id=t.project_id AND a.channel_id=t.channel_id))`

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
		var created time.Time
		var finished *time.Time
		err = row.Scan(&v.message, &v.member, &v.steps.TurnID, &v.steps.State, &v.steps.Count, &v.steps.Failed, &v.steps.Uncertain, &v.steps.Cropped,
			&v.steps.QuestionMessageID, &v.steps.TaskID, jsonInto(&v.steps.Tools), when(&created), maybeWhen(&finished))
		v.steps.ElapsedMS = runElapsedMS(v.steps.State, created, finished)
		return
	}, `WITH requested AS (SELECT value AS id FROM json_each(?)),
	linked AS (
		SELECT m.id AS message_id,t.id AS turn_id,'' AS question_id FROM requested m
		CROSS JOIN turns t ON t.reply_message_id=m.id WHERE t.reply_message_id<>''
		UNION ALL
		SELECT m.id,a.entity_id,'' FROM requested m CROSS JOIN audit_events a ON json_extract(a.payload_json,'$.message_id')=m.id
		JOIN turns t ON t.id=a.entity_id AND t.project_id=a.project_id AND t.channel_id=a.channel_id AND t.member_id=a.actor_id
		WHERE a.event_type='run_message' AND a.entity_type='turn' AND t.reply_message_id=''
		AND NOT EXISTS(SELECT 1 FROM audit_events n WHERE n.entity_type='turn' AND n.entity_id=t.id AND n.seq>a.seq
			AND n.project_id=t.project_id AND n.channel_id=t.channel_id AND n.actor_id=t.member_id AND n.event_type='run_message')
		UNION ALL
		SELECT m.id,t.id,m.id FROM requested m
		CROSS JOIN decisions d ON d.source_message_id=m.id AND d.kind='decision' AND d.author_turn_id IS NOT NULL
		JOIN turns t ON t.id=d.author_turn_id AND t.reply_message_id=''
		WHERE `+replyQuestion+`
		AND NOT EXISTS(SELECT 1 FROM audit_events a WHERE a.entity_type='turn' AND a.entity_id=t.id
			AND a.project_id=t.project_id AND a.channel_id=t.channel_id AND a.actor_id=t.member_id AND a.event_type='run_message')
		AND m.id=(SELECT q.id FROM decisions d JOIN messages q ON q.id=d.source_message_id
			WHERE `+replyQuestion+` AND q.sender_id=t.member_id AND q.source_kind='member'
			AND q.project_id=t.project_id AND q.channel_id=t.channel_id AND q.task_id IS t.task_id
			ORDER BY q.sequence DESC LIMIT 1)
	)
	SELECT l.message_id,t.member_id,t.id,t.state,count(*),count(*) FILTER (WHERE tool.value->>'state'='failed'),
		count(*) FILTER (WHERE tool.value->>'state' IN ('pending','running')),COALESCE(t.receipt_json->>'tools_cropped',0),l.question_id,COALESCE(t.task_id,''),
		CASE WHEN EXISTS (
			SELECT 1 FROM decisions d WHERE `+replyQuestion+` AND d.recipient_id='user' AND d.status='open'
			AND (d.expires_at IS NULL OR d.expires_at>?4) AND `+decisionPolicyCurrent+`
			AND (`+decisionTaskCurrent+`) AND (`+decisionOwnerCurrent+`) AND (`+decisionSourceCurrent+`)
		) THEN (SELECT json_group_array(json(item.value) ORDER BY item.key) FROM
			(SELECT key,value FROM json_each(t.receipt_json,'$.tools') ORDER BY key DESC LIMIT 12) item) END,
		t.created_at, t.receipt_json->>'finished_at'
	FROM linked l CROSS JOIN turns t ON t.id=l.turn_id
	CROSS JOIN wakeups w ON w.id=t.wakeup_id CROSS JOIN json_each(NULLIF(t.receipt_json,''),'$.tools') tool
	WHERE t.project_id=?2 AND t.channel_id=?3 AND `+activeQueueScope("t")+`
	GROUP BY l.message_id,t.id`, jsonArray(ids), scope.ProjectID, scope.ChannelID, nowUTC())
	for _, row := range rows {
		if m := messages[row.message]; m != nil && m.SenderID == row.member {
			m.ReplySteps = &row.steps
		}
	}
	return err
}
