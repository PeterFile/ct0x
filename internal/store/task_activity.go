package store

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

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
), events(kind,actor,target,body,message,run,at,turn_reason,receipt_reason,file_count) AS (
 SELECT 'created',COALESCE(m.sender_id,'user'),'','',m.id,'',t.created_at,'','',0
 FROM tasks t LEFT JOIN messages m ON m.id=(
  SELECT origin_message_id FROM mandates WHERE project_id=?1 AND channel_id=?2 AND task_id=?3
  ORDER BY authority_generation,created_at LIMIT 1)
 WHERE t.project_id=?1 AND t.channel_id=?2 AND t.id=?3
 UNION ALL
 SELECT 'assigned',worker_member_id,'','','','',created_at,'','',0 FROM assignments
 WHERE project_id=?1 AND channel_id=?2 AND task_id=?3
 UNION ALL
 SELECT 'started',member_id,'','','',id,created_at,'','',0 FROM runs WHERE state!='not_started'
 UNION ALL
 SELECT CASE WHEN c.at IS NOT NULL AND r.state='succeeded' THEN 'delivery' ELSE r.state END,
 r.member_id,
 '',
 COALESCE(NULLIF(reply.content,''),(
  SELECT msg.content FROM audit_events ae
  JOIN messages msg ON msg.id=json_extract(ae.payload_json,'$.message_id')
   AND msg.project_id=?1 AND msg.channel_id=?2 AND msg.background=0 AND msg.sender_id=r.member_id
  WHERE ae.entity_type='turn' AND ae.entity_id=r.id
   AND ae.project_id=?1 AND ae.channel_id=?2 AND ae.actor_id=r.member_id AND ae.event_type='run_message'
  ORDER BY ae.seq DESC LIMIT 1),''),
 r.reply_message_id,
 r.id,
 r.updated_at,
 COALESCE(t.reason,''),
 CASE WHEN COALESCE(t.receipt_json,'')<>'' THEN COALESCE(json_extract(t.receipt_json,'$.reason'),'') ELSE '' END,
 COALESCE((SELECT json_array_length(rc.files_json) FROM run_changes rc WHERE rc.turn_id=r.id AND rc.project_id=?1 AND rc.channel_id=?2),0)
 FROM runs r
 LEFT JOIN turns t ON t.id=r.id
 LEFT JOIN attempts a ON a.turn_id=t.id AND a.task_id=?3
 LEFT JOIN completions c ON c.attempt_id=a.id
 LEFT JOIN messages reply ON reply.id=r.reply_message_id AND reply.project_id=?1 AND reply.channel_id=?2 AND reply.background=0 AND reply.sender_id=r.member_id
 WHERE r.state NOT IN ('starting','running')
 UNION ALL
 SELECT 'delegated',COALESCE(notice.sender_id,d.delegator_member_id,d.owner_member_id),d.member_id,d.question,l.message_id,d.author_turn_id,d.created_at,'','',0
 FROM task_work_delegations d LEFT JOIN deliveries l ON l.id=d.delivery_id
 LEFT JOIN messages notice ON notice.id=l.message_id
 WHERE d.project_id=?1 AND d.channel_id=?2 AND d.task_id=?3
 UNION ALL
 SELECT 'input',COALESCE(m.sender_id,'user'),'',i.content,i.source_message_id,'',i.created_at,'','',0
 FROM task_work_inputs i LEFT JOIN messages m ON m.id=i.source_message_id
 WHERE i.project_id=?1 AND i.channel_id=?2 AND i.task_id=?3
 UNION ALL
 SELECT CASE WHEN kind='handover' THEN 'handover_request' ELSE 'question' END,author_member_id,'',question_json->>'text',source_message_id,author_turn_id,created_at,'','',0
 FROM decisions WHERE project_id=?1 AND channel_id=?2 AND task_id=?3
 UNION ALL
 SELECT CASE WHEN kind='handover' THEN 'handover_response' ELSE 'answer' END,answer_actor_id,'',answer_text,answer_reply_message_id,'',answered_at,'','',0
 FROM decisions WHERE project_id=?1 AND channel_id=?2 AND task_id=?3 AND answered_at IS NOT NULL
 UNION ALL
 SELECT 'completed','','','','','',at,'','',0 FROM completions
 UNION ALL
 SELECT 'stopped','','',cancel_reason,'','',cancelled_at,'','',0 FROM tasks
 WHERE project_id=?1 AND channel_id=?2 AND id=?3 AND cancelled_at IS NOT NULL
 UNION ALL
 SELECT event_type,actor_id,'','',payload_json->>'notice_id','',created_at,'','',0 FROM audit_events
 WHERE project_id=?1 AND channel_id=?2 AND entity_id=?3 AND (entity_type='task_pause' OR (entity_type='task' AND event_type='task_reopened'))
) SELECT kind,COALESCE(actor,''),target,COALESCE(body,''),COALESCE(m.id,''),COALESCE(run,''),at,COALESCE(turn_reason,''),COALESCE(receipt_reason,''),COALESCE(file_count,0)
 FROM events LEFT JOIN messages m ON m.id=events.message AND m.project_id=?1 AND m.channel_id=?2 AND m.background=0
 ORDER BY at`

func isRunTerminalEventKind(kind string) bool {
	switch kind {
	case "delivery", "succeeded", "unknown", "failed", "not_started",
		"failed_reconciled", "aborted", "aborted_after_crash", "truncated", "cancel_requested":
		return true
	default:
		return false
	}
}

func truncateActivityExcerpt(raw string, maxRunes int) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || maxRunes <= 0 {
		return ""
	}
	runes := []rune(trimmed)
	if len(runes) <= maxRunes {
		return trimmed
	}
	return string(runes[:maxRunes]) + "…"
}

func sanitizeActivityReason(raw string) string {
	lower := strings.ToLower(raw)
	switch {
	case strings.Contains(lower, "timeout") || strings.Contains(raw, "超时"):
		return "执行超时"
	case strings.Contains(lower, "permission") || strings.Contains(raw, "权限"):
		return "执行权限不足"
	case strings.Contains(raw, "预算"):
		return "执行预算不足"
	case strings.Contains(raw, "连接"):
		return "连接异常"
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || !utf8.ValidString(trimmed) || strings.ContainsAny(trimmed, "/\\\r\n\x00") || utf8.RuneCountInString(trimmed) > 160 {
		return ""
	}
	return trimmed
}

func runActivityBody(kind, replyText, turnReason, receiptReason string, fileCount int) string {
	excerpt := truncateActivityExcerpt(replyText, 360)
	reason := sanitizeActivityReason(turnReason)
	receipt := sanitizeActivityReason(receiptReason)
	switch kind {
	case "delivery", "succeeded":
		if excerpt != "" {
			return excerpt
		}
		if fileCount > 0 {
			return fmt.Sprintf("已产出 %d 份文件变更", fileCount)
		}
		return ""
	case "unknown":
		if excerpt != "" {
			if fileCount > 0 {
				return fmt.Sprintf("%s（含 %d 份文件变更）", excerpt, fileCount)
			}
			return excerpt
		}
		if fileCount > 0 {
			return fmt.Sprintf("本轮已产生 %d 份文件变更，等待核对终态", fileCount)
		}
		if reason != "" {
			return reason
		}
		if receipt != "" {
			return receipt
		}
		return ""
	case "failed", "not_started", "failed_reconciled", "aborted", "aborted_after_crash", "truncated":
		if reason != "" && reason != "已核对执行记录" {
			return reason
		}
		if excerpt != "" {
			return excerpt
		}
		if receipt != "" && receipt != "已核对执行记录" {
			return receipt
		}
		if reason != "" {
			return reason
		}
		if fileCount > 0 {
			return fmt.Sprintf("本轮中断前已修改 %d 份文件", fileCount)
		}
		return ""
	default:
		return reason
	}
}

func (r repository) TaskActivity(s domain.Scope, id domain.ID) ([]domain.TaskEvent, error) {
	events, err := readList(r, func(row scanner) (e domain.TaskEvent, err error) {
		var turnReason, receiptReason string
		var fileCount int
		err = row.Scan(&e.Kind, &e.Actor, &e.Target, &e.Body, &e.Message, &e.Run, when(&e.At), &turnReason, &receiptReason, &fileCount)
		if err != nil {
			return
		}
		if isRunTerminalEventKind(e.Kind) {
			e.Body = runActivityBody(e.Kind, e.Body, turnReason, receiptReason, fileCount)
		}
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
