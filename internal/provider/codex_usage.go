package provider

import (
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/usage"
)

type codexReading struct {
	usage  *domain.Usage
	writes *int64
}

func (u *codexUsage) reading() codexReading {
	if u == nil {
		return codexReading{}
	}
	return codexReading{usage: u.observation(), writes: u.CacheWriteInputTokens}
}

func (r codexReading) delta(base codexReading) codexReading {
	d := codexReading{usage: usageDelta(r.usage, base.usage)}
	if d.usage != nil && r.writes != nil && base.writes != nil && *r.writes >= *base.writes && *base.writes >= 0 {
		writes := *r.writes - *base.writes
		if writes <= d.usage.InputTokens-d.usage.CacheReadTokens {
			d.writes = &writes
		}
	}
	return d
}

func (r codexReading) call() (domain.UsageCall, bool) {
	if r.usage == nil || *r.usage == (domain.Usage{}) {
		return domain.UsageCall{}, false
	}
	tokens := domain.UsageTokens{Input: r.usage.InputTokens - r.usage.CacheReadTokens, Output: r.usage.OutputTokens, CacheRead: r.usage.CacheReadTokens}
	if r.writes != nil {
		if *r.writes < 0 || *r.writes > tokens.Input {
			return domain.UsageCall{}, false
		}
		tokens.Input -= *r.writes
		tokens.CacheWrite = *r.writes
	}
	return domain.UsageCall{Time: time.Now().UTC(), UsageTokens: tokens, CacheWriteUnknown: r.writes == nil, CostBasis: domain.UsageUnknown}, usage.ValidTokens(tokens)
}

type codexMeter struct {
	baseline, latest codexReading
	first, rawFirst  *domain.Usage
	responses        map[string]bool
	totals           map[domain.Usage]bool
	raw, calls       []domain.UsageCall
	incomplete       bool
}

func (m *codexMeter) resume(total *codexUsage) {
	if m.baseline.usage == nil && m.latest.usage == nil {
		m.baseline = total.reading()
	}
}

func (m *codexMeter) response(id string, raw *codexUsage) {
	if id == "" || m.responses[id] {
		return
	}
	u := raw.reading()
	if m.responses == nil {
		m.responses = make(map[string]bool)
		m.rawFirst = u.usage
	}
	m.responses[id] = true
	if call, ok := u.call(); ok {
		m.raw = append(m.raw, call)
	}
}

func (m *codexMeter) update(u codexTokenUsage) {
	total := u.Total.reading()
	if total.usage == nil {
		m.incomplete = true
		return
	}
	if m.totals[*total.usage] {
		return
	}
	prior := m.latest
	if m.totals == nil {
		m.totals = make(map[domain.Usage]bool)
		prior = m.baseline
	}
	m.totals[*total.usage] = true
	m.latest = total
	delta := total.delta(prior)
	if delta.usage == nil || u.Last == nil {
		m.incomplete = true
		return
	}
	last := u.Last.reading()
	if last.usage == nil || *delta.usage != *last.usage {
		m.incomplete = true
		return
	}
	if len(m.totals) == 1 {
		m.first = last.usage
	}
	if delta.writes != nil {
		if last.writes != nil && *delta.writes != *last.writes {
			m.incomplete = true
			return
		}
		last.writes = delta.writes
	}
	call, ok := last.call()
	if !ok {
		m.incomplete = true
		return
	}
	m.calls = append(m.calls, call)
}

func (m *codexMeter) record(r *domain.ExecutionReceipt, model string, detail bool) {
	total := m.latest.delta(m.baseline)
	r.Usage, r.FirstCallUsage = total.usage, m.first
	if total.writes != nil {
		r.Accounting = &domain.InferenceAccounting{Usage: r.Usage, CacheWriteTokens: total.writes, Complete: r.State == domain.RunSucceeded}
	}
	completeResponses := len(m.raw) > 0 && len(m.raw) == len(m.responses) && len(m.raw) >= len(m.totals) &&
		(m.latest.usage == nil || m.baseline.usage == nil || total.matches(m.raw))
	completeUpdates := !m.incomplete && total.matches(m.calls)
	var calls []domain.UsageCall
	switch {
	case completeUpdates && (!completeResponses || len(m.raw) == len(m.calls) && total.writes != nil):
		calls = m.calls
	case completeResponses:
		calls, r.FirstCallUsage = m.raw, m.rawFirst
	case m.latest.usage == nil:
		r.FirstCallUsage = m.rawFirst
	}
	if !detail {
		return
	}
	r.UsageCalls = calls
	for i := range r.UsageCalls {
		r.UsageCalls[i].Model = model
	}
}

func (r codexReading) matches(calls []domain.UsageCall) bool {
	if r.usage == nil {
		return false
	}
	remaining := *r.usage
	var written int64
	known := true
	for _, c := range calls {
		remaining.InputTokens -= c.Input + c.CacheRead + c.CacheWrite
		remaining.CacheReadTokens -= c.CacheRead
		remaining.OutputTokens -= c.Output
		if remaining.InputTokens < 0 || remaining.CacheReadTokens < 0 || remaining.OutputTokens < 0 {
			return false
		}
		written += c.CacheWrite
		known = known && !c.CacheWriteUnknown
	}
	return remaining == (domain.Usage{}) && (!known || r.writes == nil || written == *r.writes)
}
