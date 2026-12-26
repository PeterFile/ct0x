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

func (l *Ledger) count(r domain.UsageRow, groups receiptGroups) {
	groups.addRow(&l.report.Totals, r)
	date := r.Time.Local().Format(time.DateOnly)
	if l.days[date] == nil {
		l.days[date] = &domain.UsageDay{Date: date}
	}
	groups.addRow(&l.days[date].UsageTotals, r)
	share := func(by, id, name string) {
		m := l.shares[by]
		if m == nil {
			m = map[string]*domain.UsageShare{}
			l.shares[by] = m
		}
		if m[id] == nil {
			entry := &domain.UsageShare{ID: id, Name: name}
			if by != "model" && by != "project" && by != "account" {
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
	if r.DirectChatID == "" || r.ProjectID != "" {
		share("project", string(r.ProjectID), r.ProjectName)
	}
	if r.DirectChatID == "" {
		share("channel", string(r.ChannelID), r.ChannelName)
		share("member", string(r.MemberID), r.MemberName)
	}
	if r.TaskID != "" {
		share("task", string(r.TaskID), r.TaskTitle)
	}
	share("session", string(r.SessionID), string(r.SessionID))
	share("model", r.Model, r.Model)
	share("account", string(r.AccountID), r.ProviderID+" · "+r.AccountName)
}

func (l *Ledger) sum() {
	first, last := l.query.From, l.query.To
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
	for _, by := range []string{"project", "channel", "task", "member", "account", "model", "session"} {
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
