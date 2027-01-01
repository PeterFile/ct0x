package usage

import (
	"math"

	"agentworkspace/internal/domain"
)

type receiptGroups map[*domain.UsageTotals]int

func (groups receiptGroups) reconcile(r domain.UsageReceipt, summary bool) {
	kind, whole := receiptCost(r.Accounting.Cost)
	var tokens domain.Usage
	var writes int64
	var known float64
	var missing int
	conflict := whole == nil
	for _, call := range r.Calls {
		tokens.InputTokens += call.Input + call.CacheRead + call.CacheWrite
		tokens.OutputTokens += call.Output
		tokens.CacheReadTokens += call.CacheRead
		writes += call.CacheWrite
		if call.CostUSD == nil {
			missing++
		} else if call.CostBasis != kind || !validCost(*call.CostUSD) {
			conflict = true
		} else {
			known += *call.CostUSD
		}
	}
	a := r.Accounting
	incomplete := !a.Complete || a.Usage != nil && *a.Usage != tokens || r.Usage != nil && *r.Usage != tokens ||
		a.CacheWriteTokens != nil && *a.CacheWriteTokens != writes
	var remainder float64
	if !conflict {
		remainder = *whole - known
		if math.Abs(remainder) <= math.Max(*whole, known)*1e-12 {
			remainder = 0
		}
		if missing == 0 && remainder == 0 {
			return
		}
		conflict = remainder < 0 || missing == 0
	}
	for total, count := range groups {
		costs := &total.TurnCosts
		switch {
		case count != len(r.Calls) || incomplete:
			costs.Partial++
		case conflict:
			costs.Conflicts++
		default:
			costs.Applied++
			if summary {
				costs.CoveredCalls += missing
			}
			addCost(total, domain.UsageCall{CostBasis: kind, CostUSD: &remainder})
			switch kind {
			case domain.UsageActual:
				costs.ActualUSD += remainder
			case domain.UsageEstimated:
				costs.EstimatedUSD += remainder
			case domain.UsageSubscription:
				costs.SubscriptionUSD += remainder
			}
		}
	}
}
