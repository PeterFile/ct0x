package store

import (
	"slices"

	"agentworkspace/internal/domain"
)

const taskActivity = `WITH completions(attempt_id,at) AS (
 SELECT completed_attempt_id,completed_at FROM tasks
 WHERE project_id=?1 AND channel_id=?2 AND id=?3 AND completed_at IS NOT NULL
 UNION ALL
 SELECT payload_json->>'previous_attempt_id',payload_json->>'completed_at' FROM audit_events
 WHERE project_id=?1 AND channel_id=?2 AND entity_id=?3 AND entity_type='task' AND event_type='task_reopened'
 AND payload_json->>'completed_at' IS NOT NULL
), runs AS (
 SELECT id,member_id,state,created_at,updated_at,reply_message_id FROM turns
 WHERE project_id=?1 AND channel_id=?2 AND task_id=?3
 UNION
 SELECT x.id,x.member_id,x.state,x.created_at,x.updated_at,x.reply_message_id ` + taskDiscussionWakes + `
 JOIN turns x ON x.wakeup_id=w.id AND x.project_id=w.project_id AND x.channel_id=w.channel_id
 WHERE a.project_id=?1 AND a.channel_id=?2 AND a.task_id=?3
 UNION
 SELECT '',COALESCE(b.worker_member_id,a.actor_id),a.state,a.created_at,a.updated_at,NULL
 FROM attempts a LEFT JOIN assignments b ON b.id=a.assignment_id
 WHERE a.project_id=?1 AND a.channel_id=?2 AND a.task_id=?3 AND a.turn_id IS NULL
), events(kind,actor,target,body,message,run,at) AS (
 SELECT 'created',COALESCE(m.sender_id,'user'),'','',m.id,'',t.created_at
 FROM tasks t LEFT JOIN messages m ON m.id=(
  SELECT origin_message_id FROM mandates WHERE project_id=?1 AND channel_id=?2 AND task_id=?3
  ORDER BY authority_generation,created_at LIMIT 1)
 WHERE t.project_id=?1 AND t.channel_id=?2 AND t.id=?3
 UNION ALL
 SELECT 'assigned',worker_member_id,'','','','',created_at FROM assignments
 WHERE project_id=?1 AND channel_id=?2 AND task_id=?3
 UNION ALL
 SELECT 'started',member_id,'','','',id,created_at FROM runs WHERE state!='not_started'
 UNION ALL
 SELECT CASE WHEN c.at IS NOT NULL AND r.state='succeeded' THEN 'delivery' ELSE r.state END,r.member_id,'',CASE
 WHEN c.at IS NOT NULL AND r.state='succeeded' THEN substr(reply.content,1,360) || CASE WHEN length(reply.content)>360 THEN '…' ELSE '' END
 WHEN r.state IN ('failed','not_started','failed_reconciled') THEN
 CASE WHEN t.reason LIKE '%timeout%' OR t.reason LIKE '%超时%' THEN '执行超时'
 WHEN t.reason LIKE '%权限%' OR t.reason LIKE '%permission%' THEN '执行权限不足'
 WHEN t.reason LIKE '%预算%' THEN '执行预算不足'
 WHEN t.reason LIKE '%连接%' THEN '连接异常' END END,r.reply_message_id,r.id,r.updated_at FROM runs r
 LEFT JOIN turns t ON t.id=r.id
 LEFT JOIN attempts a ON a.turn_id=t.id AND a.task_id=?3
 LEFT JOIN completions c ON c.attempt_id=a.id
 LEFT JOIN messages reply ON reply.id=r.reply_message_id AND reply.project_id=?1 AND reply.channel_id=?2 AND reply.background=0 AND reply.sender_id=r.member_id
 WHERE r.state NOT IN ('starting','running')
 UNION ALL
 SELECT 'delegated',COALESCE(notice.sender_id,d.delegator_member_id,d.owner_member_id),d.member_id,d.question,l.message_id,d.author_turn_id,d.created_at
 FROM task_work_delegations d LEFT JOIN deliveries l ON l.id=d.delivery_id
 LEFT JOIN messages notice ON notice.id=l.message_id
 WHERE d.project_id=?1 AND d.channel_id=?2 AND d.task_id=?3
 UNION ALL
 SELECT 'input',COALESCE(m.sender_id,'user'),'',i.content,i.source_message_id,'',i.created_at
 FROM task_work_inputs i LEFT JOIN messages m ON m.id=i.source_message_id
 WHERE i.project_id=?1 AND i.channel_id=?2 AND i.task_id=?3
 UNION ALL
 SELECT CASE WHEN kind='handover' THEN 'handover_request' ELSE 'question' END,author_member_id,'',question_json->>'text',source_message_id,author_turn_id,created_at
 FROM decisions WHERE project_id=?1 AND channel_id=?2 AND task_id=?3
 UNION ALL
 SELECT CASE WHEN kind='handover' THEN 'handover_response' ELSE 'answer' END,answer_actor_id,'',answer_text,answer_reply_message_id,'',answered_at
 FROM decisions WHERE project_id=?1 AND channel_id=?2 AND task_id=?3 AND answered_at IS NOT NULL
 UNION ALL
 SELECT 'completed','','','','','',at FROM completions
 UNION ALL
 SELECT 'stopped','','',cancel_reason,'','',cancelled_at FROM tasks
 WHERE project_id=?1 AND channel_id=?2 AND id=?3 AND cancelled_at IS NOT NULL
 UNION ALL
 SELECT event_type,actor_id,'','',payload_json->>'notice_id','',created_at FROM audit_events
 WHERE project_id=?1 AND channel_id=?2 AND entity_id=?3 AND (entity_type='task_pause' OR (entity_type='task' AND event_type='task_reopened'))
) SELECT kind,COALESCE(actor,''),target,COALESCE(body,''),COALESCE(m.id,''),COALESCE(run,''),at
 FROM events LEFT JOIN messages m ON m.id=events.message AND m.project_id=?1 AND m.channel_id=?2 AND m.background=0
 ORDER BY at`

func (r repository) TaskActivity(s domain.Scope, id domain.ID) ([]domain.TaskEvent, error) {
	events, err := readList(r, func(row scanner) (e domain.TaskEvent, err error) {
		err = row.Scan(&e.Kind, &e.Actor, &e.Target, &e.Body, &e.Message, &e.Run, when(&e.At))
		return
	}, taskActivity, s.ProjectID, s.ChannelID, id)
	if err != nil {
		return nil, err
	}
	reports, err := readList(r, scanWorkReport, workReportSelect, s.ProjectID, s.ChannelID, id)
	if err != nil {
		return nil, err
	}
	for _, report := range reports {
		kind := report.Kind
		if report.Outcome != "" {
			kind = "outcome_" + string(report.Outcome)
		}
		events = append(events, domain.TaskEvent{Kind: kind, Actor: report.MemberID, Body: report.Report, Run: report.AuthorTurnID, At: report.CreatedAt})
	}
	slices.SortStableFunc(events, func(a, b domain.TaskEvent) int { return a.At.Compare(b.At) })
	return events, nil
}
