package store

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

const traceIndexes = `CREATE INDEX IF NOT EXISTS idx_trace_decisions ON decisions(project_id,channel_id,author_turn_id)
	WHERE author_turn_id IS NOT NULL;
	CREATE INDEX IF NOT EXISTS idx_trace_task ON turns(project_id,channel_id,task_id,created_at,id)
	WHERE task_id IS NOT NULL;`

const traceAnchor = `SELECT t.project_id,t.channel_id,COALESCE(t.task_id,''),COALESCE(b.root_message_id,d.message_id)
	FROM turns t JOIN deliveries d ON d.id=t.delivery_id
	LEFT JOIN root_budget_deliveries b ON b.delivery_id=d.id
	JOIN projects p ON p.id=t.project_id AND p.archived_at IS NULL
	JOIN channels c ON c.id=t.channel_id AND c.project_id=p.id AND c.archived_at IS NULL
	WHERE t.id=?`

const traceGrantAccess = `NOT EXISTS (SELECT 1 FROM turn_execution_roots x JOIN workspace_grants g ON g.id=x.source_grant_id
		WHERE x.turn_id=t.id AND g.status='revoked')
	AND NOT EXISTS (SELECT 1 FROM assignments a JOIN mandates ma ON ma.id=a.mandate_id
		JOIN json_each(ma.grant_ids_json) ref LEFT JOIN workspace_grants g ON g.id=ref.value
		WHERE a.id=w.assignment_id AND COALESCE(g.status,'')<>'active')`

const traceRuns = `WITH RECURSIVE roots(id) AS (
	SELECT ?4
	UNION
	SELECT b.root_message_id FROM roots x
	JOIN decisions q ON q.answer_reply_message_id=x.id AND q.project_id=?1 AND q.channel_id=?2
	JOIN turns t ON t.id=q.author_turn_id
	JOIN root_budget_deliveries b ON b.delivery_id=t.delivery_id
	WHERE q.task_id IS NULL AND q.status='answered'
	UNION
	SELECT q.answer_reply_message_id FROM roots x
	CROSS JOIN root_budget_deliveries b ON b.root_message_id=x.id AND b.project_id=?1 AND b.channel_id=?2
	JOIN wakeups w ON w.delivery_id=b.delivery_id
	JOIN turn_wakeups tw ON tw.wakeup_id=w.id
	CROSS JOIN decisions q ON q.author_turn_id=tw.turn_id AND q.project_id=?1 AND q.channel_id=?2
	WHERE q.task_id IS NULL AND q.status='answered'
	LIMIT ?6
), candidates(id) AS (
	SELECT ?5
	UNION
	SELECT id FROM (SELECT id FROM turns WHERE project_id=?1 AND channel_id=?2 AND task_id=?3
		ORDER BY created_at DESC,id DESC LIMIT ?6)
	UNION
	SELECT tw.turn_id FROM roots x
	CROSS JOIN root_budget_deliveries b ON b.root_message_id=x.id AND b.project_id=?1 AND b.channel_id=?2
	JOIN wakeups w ON w.delivery_id=b.delivery_id
	JOIN turn_wakeups tw ON tw.wakeup_id=w.id
	WHERE w.task_id IS NULL
)
SELECT t.id,COALESCE(t.task_id,''),t.member_id,m.name,t.state,d.message_id,COALESCE(b.root_message_id,''),
	t.reply_message_id,t.created_at,t.accepted_at,
	CASE WHEN t.state NOT IN ` + activeRunStates + ` THEN COALESCE(NULLIF(t.receipt_json,'')->>'finished_at',t.updated_at) END,
	t.wakeup_id,t.delivery_id,t.updated_at,w.reason,w.created_at,COALESCE(w.state='pending' AND w.retry_of_turn_id=t.id,0),
	COALESCE(e.message_json->>'parent_delivery_id','')
FROM candidates a JOIN turns t ON t.id=a.id
JOIN channel_members m ON m.id=t.member_id AND m.project_id=t.project_id AND m.channel_id=t.channel_id
JOIN wakeups w ON w.id=t.wakeup_id
JOIN deliveries d ON d.id=t.delivery_id
LEFT JOIN root_budget_deliveries b ON b.delivery_id=t.delivery_id
LEFT JOIN channel_discussion_events e ON e.message_id=d.message_id AND e.project_id=t.project_id AND e.channel_id=t.channel_id
WHERE t.project_id=?1 AND t.channel_id=?2
	AND ` + traceGrantAccess + `
ORDER BY t.id=?5 DESC,t.created_at DESC,t.id DESC LIMIT ?6`

type traceRow struct {
	domain.TraceRun
	wake, delivery, parentDelivery domain.ID
	retryPending                   bool
	updated, queued                time.Time
	reason                         string
}

func (r repository) AgentRunTrace(id domain.ID) (domain.RunTrace, error) {
	var trace domain.RunTrace
	var root domain.ID
	if err := r.tx.QueryRowContext(r.ctx, traceAnchor, id).Scan(&trace.ProjectID, &trace.ChannelID, &trace.TaskID, &root); err != nil {
		return trace, dbError(err)
	}
	rows, err := readList(r, func(row scanner) (v traceRow, err error) {
		err = row.Scan(&v.ID, &v.TaskID, &v.MemberID, &v.MemberName, &v.State, &v.MessageID, &v.RootMessageID,
			&v.ReplyMessageID, when(&v.CreatedAt), maybeWhen(&v.AcceptedAt), maybeWhen(&v.FinishedAt),
			&v.wake, &v.delivery, when(&v.updated), &v.reason, when(&v.queued), &v.retryPending, &v.parentDelivery)
		return
	}, traceRuns, trace.ProjectID, trace.ChannelID, nullZero(trace.TaskID), root, id, maxLimit+1)
	if err != nil {
		return trace, err
	}
	if len(rows) == 0 || rows[0].ID != id {
		return domain.RunTrace{}, domain.NotFound
	}
	trace.RunID = id
	if len(rows) > maxLimit {
		rows, trace.Partial = rows[:maxLimit], true
	}
	slices.SortFunc(rows, func(a, b traceRow) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	if err := r.linkTrace(&trace, rows); err != nil {
		return domain.RunTrace{}, err
	}
	summarizeTrace(&trace)
	slices.SortFunc(trace.Links, func(a, b domain.TraceLink) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.SourceID, b.SourceID), cmp.Compare(a.ToRunID, b.ToRunID))
	})
	return trace, nil
}

func (r repository) linkTrace(trace *domain.RunTrace, rows []traceRow) error {
	ids := make([]domain.ID, 0, len(rows))
	runs := make(map[domain.ID]traceRow)
	first := make(map[domain.ID]domain.ID)
	last := make(map[domain.ID]traceRow)
	answers := make(map[domain.ID]domain.ID)
	resumed := make(map[domain.ID]traceRow)
	trace.Links = []domain.TraceLink{}
	for _, row := range rows {
		ids = append(ids, row.ID)
		trace.Runs = append(trace.Runs, row.TraceRun)
		runs[row.ID] = row
	}
	for _, row := range rows {
		if row.retryPending {
			trace.Links = append(trace.Links, domain.TraceLink{Kind: domain.TraceRetry, SourceID: row.ID, FromRunID: row.ID,
				MemberID: row.MemberID, State: "pending", CreatedAt: row.updated})
		}
		if prior, ok := last[row.delivery]; ok && prior.wake == row.wake && prior.State == domain.RunNotStarted {
			trace.Links = append(trace.Links, domain.TraceLink{Kind: domain.TraceRetry, SourceID: prior.ID, FromRunID: prior.ID,
				ToRunID: row.ID, MemberID: row.MemberID, State: "claimed", CreatedAt: prior.updated, FinishedAt: &row.CreatedAt})
		}
		last[row.delivery] = row
		if first[row.delivery] != "" {
			continue
		}
		first[row.delivery] = row.ID
		if row.reason == "decision_answer" {
			answers[row.MessageID] = row.ID
		}
		if parent, ok := last[row.parentDelivery]; ok {
			trace.Links = append(trace.Links, domain.TraceLink{Kind: domain.TraceDiscussion, SourceID: row.MessageID, FromRunID: parent.ID,
				ToRunID: row.ID, MemberID: row.MemberID, State: "claimed", CreatedAt: row.queued, FinishedAt: &row.CreatedAt})
		}
		if author, ok := strings.CutPrefix(string(row.wake), domain.DelegationBatchIDPrefix); ok {
			if source, ok := runs[domain.ID(author)]; ok && source.TaskID == row.TaskID && source.MemberID == row.MemberID {
				resumed[source.ID] = row
				trace.Links = append(trace.Links, domain.TraceLink{Kind: domain.TraceResume, SourceID: row.MessageID, FromRunID: source.ID,
					ToRunID: row.ID, MemberID: row.MemberID, State: "claimed", CreatedAt: row.queued, FinishedAt: &row.CreatedAt})
			}
		}
	}
	if err := r.traceStats(trace, ids); err != nil {
		return err
	}
	if err := r.traceQuestions(trace, ids, answers); err != nil || trace.TaskID == "" {
		return err
	}
	return r.traceDelegations(trace, runs, first, resumed)
}

func (r repository) traceQuestions(trace *domain.RunTrace, ids []domain.ID, answers map[domain.ID]domain.ID) error {
	const linkLimit = 512
	questions, err := readList(r, func(s scanner) (link domain.TraceLink, err error) {
		link.Kind = domain.TraceQuestion
		var answer domain.ID
		err = s.Scan(&link.SourceID, &link.FromRunID, &link.MemberID, &link.State, when(&link.CreatedAt), maybeWhen(&link.FinishedAt), &answer)
		link.ToRunID = answers[answer]
		return
	}, `SELECT id,author_turn_id,COALESCE(owner_member_id,''),
		CASE WHEN status='open' AND expires_at<=?1 THEN 'expired' ELSE status END,created_at,
		COALESCE(answered_at,withdrawn_at,CASE WHEN expires_at<=?1 THEN expires_at END),COALESCE(answer_reply_message_id,'')
		FROM decisions WHERE project_id=?2 AND channel_id=?3 AND recipient_id='user' AND author_turn_id IN (SELECT value FROM json_each(?4))
		ORDER BY created_at,id LIMIT ?5`, nowUTC(), trace.ProjectID, trace.ChannelID, jsonArray(ids), linkLimit+1)
	if err != nil {
		return err
	}
	if len(questions) > linkLimit {
		questions, trace.Partial = questions[:linkLimit], true
	}
	trace.Links = append(trace.Links, questions...)
	return nil
}

func (r repository) traceDelegations(trace *domain.RunTrace, runs map[domain.ID]traceRow, first map[domain.ID]domain.ID, resumed map[domain.ID]traceRow) error {
	delegations, err := r.Delegations(trace.Scope, trace.TaskID, domain.PageQuery{Limit: maxLimit})
	if err != nil {
		return err
	}
	reports, err := r.WorkReports(trace.Scope, trace.TaskID, domain.PageQuery{Limit: maxLimit})
	if err != nil {
		return err
	}
	byDelegation := map[domain.ID]domain.WorkReport{}
	for _, report := range reports.Items {
		if _, ok := runs[report.AuthorTurnID]; ok && report.Kind == "delivered" {
			byDelegation[report.DelegationID] = report
		}
	}
	for _, d := range delegations.Items {
		if _, ok := runs[d.AuthorTurnID]; !ok {
			continue
		}
		link := domain.TraceLink{Kind: domain.TraceDelegation, SourceID: d.ID, FromRunID: d.AuthorTurnID, ToRunID: first[d.DeliveryID],
			MemberID: d.DelegateMemberID, State: d.Status, CreatedAt: d.CreatedAt}
		if report, ok := byDelegation[d.ID]; ok {
			link.FinishedAt = &report.CreatedAt
			resume := resumed[d.AuthorTurnID]
			back := domain.TraceLink{Kind: domain.TraceReport, SourceID: report.ID, FromRunID: report.AuthorTurnID,
				MemberID: d.DelegatorMemberID, State: report.Kind, CreatedAt: report.CreatedAt}
			if resume.ID != "" && !resume.queued.Before(report.CreatedAt) {
				back.ToRunID = resume.ID
				back.FinishedAt = &resume.CreatedAt
			}
			trace.Links = append(trace.Links, back)
		}
		trace.Links = append(trace.Links, link)
	}
	return nil
}
