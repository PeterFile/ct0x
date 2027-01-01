package usage

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

func (groups receiptGroups) addRow(t *domain.UsageTotals, r domain.UsageRow) {
	if groups != nil {
		groups[t]++
	}
	if r.Kind == "call" {
		t.Calls++
	} else {
		t.Aggregates++
	}
	t.Input += r.Input
	t.Output += r.Output
	t.CacheRead += r.CacheRead
	t.CacheWrite += r.CacheWrite
	if r.CacheWriteUnknown {
		t.UnknownCacheWrites++
	}
	addCost(t, r.UsageCall)
}

func addCost(t *domain.UsageTotals, r domain.UsageCall) {
	switch r.CostBasis {
	case domain.UsageActual:
		t.ActualCosts++
		t.ActualUSD += *r.CostUSD
	case domain.UsageEstimated:
		t.EstimatedCosts++
		t.EstimatedUSD += *r.CostUSD
	case domain.UsageSubscription:
		t.SubscriptionCosts++
		t.SubscriptionUSD += *r.CostUSD
	default:
		t.UnknownCosts++
	}
}

func (l *Ledger) day(at time.Time) *domain.UsageDay {
	date := at.In(l.query.Location).Format(time.DateOnly)
	if l.days[date] == nil {
		l.days[date] = &domain.UsageDay{Date: date}
	}
	return l.days[date]
}

func (l *Ledger) countDay(r domain.UsageRow, groups receiptGroups) {
	groups.addRow(&l.report.Totals, r)
	groups.addRow(&l.day(r.Time).UsageTotals, r)
}

func (l *Ledger) share(r domain.UsageRow, groups receiptGroups, by, id, name string) {
	m := l.shares[by]
	if m == nil {
		m = map[string]*domain.UsageShare{}
		l.shares[by] = m
	}
	if m[id] == nil {
		entry := &domain.UsageShare{ID: id, Name: name}
		if by == "model" && l.query.Summary == domain.UsageByModel {
			entry.ProviderID, entry.Model = r.ProviderID, r.Model
		}
		if by == "member" || by == "channel" || by == "session" || by == "task" || by == "agent" && strings.HasPrefix(id, "member:") {
			entry.ProjectID, entry.ProjectName = r.ProjectID, r.ProjectName
			if by != "channel" {
				entry.ChannelName = r.ChannelName
			}
			if by == "session" {
				entry.MemberName = r.MemberName
			}
		}
		m[id] = entry
	}
	groups.addRow(&m[id].UsageTotals, r)
}

func (l *Ledger) count(r domain.UsageRow, groups receiptGroups) {
	l.countDay(r, groups)
	if r.DirectChatID == "" || r.ProjectID != "" {
		l.share(r, groups, "project", string(r.ProjectID), r.ProjectName)
	}
	if r.DirectChatID == "" {
		l.share(r, groups, "channel", string(r.ChannelID), r.ChannelName)
		l.share(r, groups, "member", string(r.MemberID), r.MemberName)
	}
	if r.TaskID != "" {
		l.share(r, groups, "task", string(r.TaskID), r.TaskTitle)
	}
	l.share(r, groups, "session", string(r.SessionID), string(r.SessionID))
	l.share(r, groups, "model", r.Model, r.Model)
	l.share(r, groups, "account", string(r.AccountID), r.ProviderID+" · "+r.AccountName)
}

func (l *Ledger) sum() {
	first, last := l.period.FirstDay, l.period.LastDay
	if l.query.Summary != "" && first.IsZero() && last.IsZero() && len(l.days) > 0 {
		var start, end string
		for date := range l.days {
			if start == "" || date < start {
				start = date
			}
			end = max(end, date)
		}
		first, _ = time.Parse(time.DateOnly, start)
		last, _ = time.Parse(time.DateOnly, end)
	}
	if !first.IsZero() && !last.IsZero() && last.Before(first.AddDate(10, 0, 0)) {
		for d := first; !d.After(last); d = d.AddDate(0, 0, 1) {
			date := d.Format(time.DateOnly)
			if l.days[date] == nil {
				l.days[date] = &domain.UsageDay{Date: date}
			}
		}
	}
	l.report.Days = make([]domain.UsageDay, 0, len(l.days))
	for _, day := range l.days {
		l.report.Days = append(l.report.Days, *day)
	}
	slices.SortFunc(l.report.Days, func(a, b domain.UsageDay) int { return strings.Compare(a.Date, b.Date) })
	l.report.Rankings = map[string][]domain.UsageShare{}
	dimensions := []string{"project", "channel", "task", "member", "account", "model", "session"}
	if l.query.Summary != "" {
		dimensions = []string{"account", string(l.query.Summary)}
		if l.query.MemberID != "" {
			dimensions = append(dimensions, "member")
		}
	}
	for _, by := range dimensions {
		l.report.Rankings[by] = ranked(l.shares[by])
	}
}

func allTokens(t domain.UsageTokens) int64 {
	return t.Input + t.Output + t.CacheRead + t.CacheWrite
}

func ranked(m map[string]*domain.UsageShare) []domain.UsageShare {
	out := make([]domain.UsageShare, 0, len(m))
	for _, s := range m {
		out = append(out, *s)
	}
	slices.SortFunc(out, func(a, b domain.UsageShare) int {
		return cmp.Or(cmp.Compare(allTokens(b.UsageTokens), allTokens(a.UsageTokens)),
			cmp.Compare(b.Calls, a.Calls), strings.Compare(a.ID, b.ID))
	})
	return out
}
