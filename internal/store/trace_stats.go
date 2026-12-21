package store

import (
	"regexp"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/usage"
)

const traceUsageLimit = 512

var traceModelName = regexp.MustCompile(`^[[:alnum:]][[:alnum:]_.+-]*([:/][[:alnum:]][[:alnum:]_.+-]*)*$`)

func publicTraceModel(model string) string {
	if len(model) > 128 || !traceModelName.MatchString(model) {
		return ""
	}
	return model
}

const traceReceipts = `SELECT v.key, ` + runUsageEvidence + `,
	r.receipt_json->'$.tools',COALESCE(r.receipt_json->>'$.tools_cropped',0),
	r.receipt_json->>'$.finished_at' IS NOT NULL,r.session_id IS NOT NULL
	FROM json_each(?1) v CROSS JOIN ` + usageTurns + `
	WHERE r.id=v.value AND r.project_id=?2 AND r.channel_id=?3 AND r.receipt_json<>''
	ORDER BY v.key`

func runElapsedMS(state domain.RunState, created time.Time, finished *time.Time) *int64 {
	switch state {
	case domain.RunStarting, domain.RunRunning, domain.RunCancelRequested, domain.RunUnknown:
		return nil
	}
	if finished == nil || finished.Before(created) {
		return nil
	}
	ms := finished.Sub(created).Milliseconds()
	return &ms
}

func (r repository) traceStats(trace *domain.RunTrace, ids []domain.ID) error {
	rows, err := r.tx.QueryContext(r.ctx, traceReceipts, jsonArray(ids), trace.ProjectID, trace.ChannelID)
	if err != nil {
		return dbError(err)
	}
	defer rows.Close()
	for i := range trace.Runs {
		trace.Runs[i].Stats.IncompleteToolRuns = 1
	}
	remaining := traceUsageLimit
	for rows.Next() {
		var i int
		var receipt domain.UsageReceipt
		var tools []domain.LiveToolActivity
		var cropped, finished, hasSession bool
		if err := rows.Scan(&i, when(&receipt.Time), &receipt.Model, jsonInto(&receipt.Calls), jsonInto(&receipt.Usage), jsonInto(&receipt.Accounting),
			jsonInto(&tools), &cropped, &finished, &hasSession); err != nil {
			return dbError(err)
		}
		run := &trace.Runs[i]
		if finished {
			run.Stats.ElapsedMS = runElapsedMS(run.State, run.CreatedAt, run.FinishedAt)
		}
		run.Stats.IncompleteToolRuns = 0
		for _, tool := range tools {
			switch tool.State {
			case domain.LiveToolFailed:
				run.Stats.FailedTools++
				run.Stats.ToolCalls++
			case domain.LiveToolSucceeded, domain.LiveToolRunning:
				run.Stats.ToolCalls++
			}
			if tool.Uncertain || (tool.State != domain.LiveToolFailed && tool.State != domain.LiveToolSucceeded) {
				run.Stats.IncompleteToolRuns = 1
			}
		}
		if cropped || run.FinishedAt == nil {
			run.Stats.IncompleteToolRuns = 1
		}
		if !hasSession {
			continue
		}
		receipt.ID, receipt.RunID = run.ID, run.ID
		run.Stats.Usage = usage.SummarizeRun(receipt, &trace.Stats.Usage, func(call domain.UsageCall) {
			if remaining == 0 {
				run.UsageCallsCropped = true
				return
			}
			call.Model = publicTraceModel(call.Model)
			run.UsageCalls = append(run.UsageCalls, call)
			remaining--
		})
		if run.Stats.Usage.Aggregates != 0 {
			run.Model = publicTraceModel(receipt.Model)
		}
		if run.Stats.Usage.Calls < len(receipt.Calls) || receipt.Accounting != nil && !receipt.Accounting.Complete {
			run.Stats.IncompleteUsageRuns = 1
		}
	}
	return dbError(rows.Err())
}

func summarizeTrace(trace *domain.RunTrace) {
	var end time.Time
	closed := !trace.Partial
	total := &trace.Stats
	for i := range trace.Runs {
		run := &trace.Runs[i]
		stat := &run.Stats
		if run.State == domain.RunFailed || run.State == domain.RunFailedReconciled {
			stat.FailedRuns = 1
		}
		if stat.Usage.Calls+stat.Usage.Aggregates == 0 || run.FinishedAt == nil {
			stat.IncompleteUsageRuns = 1
		}
		total.FailedRuns += stat.FailedRuns
		total.ToolCalls += stat.ToolCalls
		total.FailedTools += stat.FailedTools
		total.IncompleteToolRuns += stat.IncompleteToolRuns
		total.IncompleteUsageRuns += stat.IncompleteUsageRuns
		if stat.ElapsedMS == nil {
			closed = false
		} else if end.Before(*run.FinishedAt) {
			end = *run.FinishedAt
		}
	}
	for _, link := range trace.Links {
		if link.FinishedAt == nil || link.FinishedAt.Before(link.CreatedAt) {
			return
		}
		if end.Before(*link.FinishedAt) {
			end = *link.FinishedAt
		}
	}
	if closed {
		ms := end.Sub(trace.Runs[0].CreatedAt).Milliseconds()
		total.ElapsedMS = &ms
	}
}
