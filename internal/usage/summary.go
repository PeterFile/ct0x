package usage

import (
	"net/url"
	"slices"
	"time"

	"agentworkspace/internal/domain"
)

func (l *Ledger) agent(r domain.UsageSource) (string, string) {
	if r.BotID != "" {
		return "bot:" + string(r.BotID), r.MemberName
	}
	if r.MemberID == "" {
		return "unassigned", ""
	}
	if agent, ok := l.agents[r.MemberID]; ok {
		return "bot:" + string(agent.BotID), agent.Name
	}
	return "member:" + string(r.MemberID), r.MemberName
}

func (l *Ledger) SetSummarySources(sources domain.UsageSummarySources) {
	l.agents = sources.Agents
	l.pending = make(map[domain.ID]int)
	q := l.query
	count := 0
	for _, task := range sources.Completions {
		if q.AgentID != "" {
			agent, _ := l.agent(domain.UsageSource{MemberID: task.MemberID})
			if agent != q.AgentID {
				continue
			}
		}
		if q.AccountID != "" || q.Model != "" || q.MissingModel {
			l.pending[task.TurnID]++
		} else {
			count++
		}
	}
	l.report.Totals.CompletedTasks = &count
}

func (l *Ledger) resolveCompletion(r domain.UsageReceipt) {
	count := l.pending[r.RunID]
	if count == 0 || r.RunID == "" {
		return
	}
	q := l.query
	delete(l.pending, r.RunID)
	if q.AccountID != "" && r.AccountID != q.AccountID || q.ProviderID != "" && r.ProviderID != q.ProviderID {
		return
	}
	if q.Model != "" || q.MissingModel {
		if len(r.Calls) > 0 {
			if !slices.ContainsFunc(r.Calls, func(call domain.UsageCall) bool { return call.Model == q.Model }) {
				return
			}
		} else if r.Model != q.Model {
			return
		}
	}
	*l.report.Totals.CompletedTasks += count
}

func (l *Ledger) countSummary(r domain.UsageRow, groups receiptGroups) {
	q := l.query
	l.share(r, groups, "account", string(r.AccountID), r.ProviderID+" · "+r.AccountName)
	if q.MemberID != "" {
		l.share(r, groups, "member", string(r.MemberID), r.MemberName)
	}
	if q.AccountID != "" && r.AccountID != q.AccountID {
		return
	}
	if q.Summary == domain.UsageByAgent {
		id, name := l.agent(r.UsageSource)
		l.share(r, groups, "agent", id, name)
		if q.AgentID != "" && id != q.AgentID {
			return
		}
	} else {
		l.share(r, groups, "model", url.PathEscape(r.ProviderID)+"/"+r.Model, r.Model)
		if (q.Model != "" || q.MissingModel) && r.Model != q.Model || q.ProviderID != "" && r.ProviderID != q.ProviderID {
			return
		}
	}
	l.countDay(r, groups)
}

func (l *Ledger) noteMissing(r domain.UsageReceipt) {
	q := l.query
	if q.AccountID != "" && q.AccountID != r.AccountID || q.ProviderID != "" && q.ProviderID != r.ProviderID {
		return
	}
	if q.AgentID != "" {
		if id, _ := l.agent(r.UsageSource); id != q.AgentID {
			return
		}
	}
	mark := func(at time.Time, model string) {
		if !l.inPeriod(at) || (q.Model != "" || q.MissingModel) && q.Model != model {
			return
		}
		l.report.Totals.Incomplete = true
		l.day(at).Incomplete = true
	}
	if len(r.Calls) == 0 {
		mark(r.Time, r.Model)
	}
	for _, call := range r.Calls {
		if call.Time.IsZero() {
			mark(r.Time, call.Model)
		} else if !ValidTokens(call.UsageTokens) || r.Accounting != nil && !r.Accounting.Complete {
			mark(call.Time, call.Model)
		}
	}
}
