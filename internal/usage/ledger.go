package usage

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

type Ledger struct {
	query   domain.UsageQuery
	period  Period
	cursor  domain.UsageRow
	report  domain.UsageReport
	days    map[string]*domain.UsageDay
	shares  map[string]map[string]*domain.UsageShare
	agents  map[domain.ID]domain.UsageAgent
	pending map[domain.ID]int
}

func NewLedger(q domain.UsageQuery) (*Ledger, error) {
	period := CalendarPeriod(q)
	if period.LastDay.Before(period.FirstDay) && !period.LastDay.IsZero() {
		return nil, domain.Invalid
	}
	if q.Location == nil {
		q.Location = time.Local
	}
	l := &Ledger{query: q, period: period, days: make(map[string]*domain.UsageDay), shares: make(map[string]map[string]*domain.UsageShare)}
	if q.Summary != "" {
		if q.Before != "" || q.Scope != (domain.Scope{}) || q.TaskID != "" || q.RunID != "" || q.SessionID != "" {
			return nil, domain.Invalid
		}
		switch q.Summary {
		case domain.UsageByModel:
			if q.AgentID != "" || q.ProviderID != "" && q.Model == "" && !q.MissingModel {
				return nil, domain.Invalid
			}
		case domain.UsageByAgent:
			if q.Model != "" || q.MissingModel || q.ProviderID != "" {
				return nil, domain.Invalid
			}
		default:
			return nil, domain.Invalid
		}
		return l, nil
	}
	if q.Limit <= 0 {
		q.Limit = 50
	}
	q.Limit = min(q.Limit, 200)
	l.query.Limit = q.Limit
	l.report.Items = make([]domain.UsageRow, 0, q.Limit+1)
	if q.Before != "" {
		var cursor struct {
			Time time.Time
			ID   string
		}
		raw, err := base64.RawURLEncoding.DecodeString(q.Before)
		if err != nil || json.Unmarshal(raw, &cursor) != nil || cursor.Time.IsZero() || cursor.ID == "" {
			return nil, domain.Invalid
		}
		l.cursor.Time, l.cursor.ID = cursor.Time, cursor.ID
	}
	return l, nil
}

func (l *Ledger) Record(r domain.UsageReceipt) {
	if l.query.Summary != "" {
		l.resolveCompletion(r)
	} else if l.query.AccountID != "" && l.query.AccountID != r.AccountID {
		return
	}
	incomplete := visitReceipt(r, l.query.Summary != "", l.add)
	if l.query.Summary != "" && (incomplete || r.Accounting != nil && !r.Accounting.Complete) {
		l.noteMissing(r)
	}
}

func SummarizeRun(r domain.UsageReceipt, total *domain.UsageTotals, visit func(domain.UsageCall)) domain.UsageTotals {
	var run domain.UsageTotals
	visitReceipt(r, false, func(row domain.UsageRow, groups receiptGroups) {
		groups.addRow(&run, row)
		groups.addRow(total, row)
		if row.Kind == "call" {
			visit(row.UsageCall)
		}
	})
	return run
}

func visitReceipt(r domain.UsageReceipt, summary bool, visit func(domain.UsageRow, receiptGroups)) (incomplete bool) {
	var groups receiptGroups
	add := func(row domain.UsageRow) {
		if row.Time.IsZero() || !ValidTokens(row.UsageTokens) {
			incomplete = true
			return
		}
		if row.CostUSD == nil || !validCost(*row.CostUSD) || (row.CostBasis != domain.UsageActual && row.CostBasis != domain.UsageEstimated && row.CostBasis != domain.UsageSubscription) {
			row.CostBasis, row.CostUSD = domain.UsageUnknown, nil
		}
		visit(row, groups)
	}
	if len(r.Calls) > 0 {
		if r.Accounting != nil && r.Accounting.Cost != nil {
			groups = make(receiptGroups)
		}
		for i, call := range r.Calls {
			var id string
			if !summary {
				id = fmt.Sprintf("%s:%08d", r.ID, i+1)
			}
			add(domain.UsageRow{ID: id, Kind: "call", UsageSource: r.UsageSource, UsageCall: call})
		}
		if len(groups) != 0 {
			groups.reconcile(r, summary)
		}
		return
	}
	row := domain.UsageRow{ID: string(r.ID), Kind: "turn", UsageSource: r.UsageSource}
	row.CacheWriteUnknown = true
	if r.RunID == "" {
		row.Kind = "compaction"
	}
	row.Model, row.Time = r.Model, r.Time
	u := r.Usage
	if a := r.Accounting; a != nil {
		if a.Usage != nil {
			u = a.Usage
		}
		if a.CacheWriteTokens != nil {
			row.CacheWrite, row.CacheWriteUnknown = *a.CacheWriteTokens, false
		}
		row.CostBasis, row.CostUSD = receiptCost(a.Cost)
	}
	if u == nil || u.InputTokens < 0 || u.CacheReadTokens < 0 || row.CacheWrite < 0 ||
		u.InputTokens < u.CacheReadTokens || u.InputTokens-u.CacheReadTokens < row.CacheWrite {
		return true
	}
	row.Input = u.InputTokens - u.CacheReadTokens - row.CacheWrite
	row.CacheRead = u.CacheReadTokens
	row.Output = u.OutputTokens
	add(row)
	return incomplete
}

func compareRows(a, b domain.UsageRow) int {
	return cmp.Or(b.Time.Compare(a.Time), strings.Compare(b.ID, a.ID))
}

func (l *Ledger) inPeriod(at time.Time) bool {
	return !at.Before(l.period.Start) && (l.period.End.IsZero() || at.Before(l.period.End))
}

func (l *Ledger) add(r domain.UsageRow, groups receiptGroups) {
	q := l.query
	if !l.inPeriod(r.Time) {
		return
	}
	if q.Summary != "" {
		l.countSummary(r, groups)
		return
	}
	if (q.Model != "" || q.MissingModel) && r.Model != q.Model {
		return
	}
	l.count(r, groups)
	if q.Before != "" && compareRows(r, l.cursor) <= 0 {
		return
	}
	l.report.Items = append(l.report.Items, r)
	if len(l.report.Items) >= 2*(q.Limit+1) {
		slices.SortFunc(l.report.Items, compareRows)
		l.report.Items = l.report.Items[:q.Limit+1]
	}
}

func ValidTokens(t domain.UsageTokens) bool {
	return t.Input >= 0 && t.Output >= 0 && t.CacheRead >= 0 && t.CacheWrite >= 0 &&
		t.Input <= math.MaxInt64-t.CacheRead && t.Input+t.CacheRead <= math.MaxInt64-t.CacheWrite &&
		t.Input+t.CacheRead+t.CacheWrite <= math.MaxInt64-t.Output
}

func (l *Ledger) Report() domain.UsageReport {
	if l.query.Summary != "" {
		if len(l.pending) > 0 {
			l.report.Totals.CompletedTasks = nil
		}
		l.sum()
		return l.report
	}
	slices.SortFunc(l.report.Items, compareRows)
	if len(l.report.Items) > l.query.Limit {
		l.report.Items = l.report.Items[:l.query.Limit]
		last := l.report.Items[len(l.report.Items)-1]
		key, _ := json.Marshal(struct {
			Time time.Time
			ID   string
		}{last.Time, last.ID})
		l.report.NextCursor = base64.RawURLEncoding.EncodeToString(key)
	}
	l.sum()
	return l.report
}
