package store

import (
	"math"
	"strconv"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/usage"
)

func budgetCharge(t domain.Turn, rate domain.BudgetRate) (domain.BudgetSpending, bool) {
	var charge domain.BudgetSpending
	r := t.Receipt
	if t.State == domain.RunNotStarted && t.AcceptedAt == nil && (r == nil || r.AcceptedAt == nil && r.Usage == nil && r.Accounting == nil && len(r.UsageCalls) == 0) {
		return charge, true
	}
	if r == nil || r.Accounting != nil && !r.Accounting.Complete {
		return charge, false
	}
	if a := r.Accounting; a != nil && a.Cost != nil {
		c := a.Cost
		v, err := strconv.ParseFloat(c.Amount, 64)
		if err != nil || c.Currency != "USD" || !(v >= 0 && v <= 1e9) {
			return charge, false
		}
		amount := int64(math.Round(v * 1e6))
		switch c.Basis {
		case domain.CostProviderReported:
			charge.ActualMicros = amount
		case domain.CostCLIEstimate, domain.CostRateEstimate:
			if !rate.Subscription {
				charge.EstimatedMicros = amount
			}
		case domain.CostSubscriptionEquivalent:
		default:
			return charge, false
		}
		return charge, true
	}
	if r.Accounting == nil && r.State != domain.RunSucceeded {
		return charge, false
	}
	var total domain.UsageTotals
	summary := usage.SummarizeRun(domain.UsageReceipt{Time: t.CreatedAt, Calls: r.UsageCalls, Usage: r.Usage, Accounting: r.Accounting}, &total, func(domain.UsageCall) {})
	if summary.Calls != len(r.UsageCalls) || summary.Calls+summary.Aggregates == 0 || summary.ActualUSD > 1e9 || summary.EstimatedUSD > 1e9 {
		return charge, false
	}
	input := summary.Input + summary.CacheRead + summary.CacheWrite
	output := summary.Output
	if len(r.UsageCalls) > 0 {
		for _, u := range []*domain.Usage{r.Usage, accountingUsage(r.Accounting)} {
			if u != nil && (u.InputTokens != input || u.OutputTokens != output) {
				return charge, false
			}
		}
	}
	charge.ActualMicros = int64(math.Round(summary.ActualUSD * 1e6))
	if rate.Subscription {
		return charge, true
	}
	charge.EstimatedMicros = int64(math.Round(summary.EstimatedUSD * 1e6))
	if summary.UnknownCosts > 0 {
		if summary.UnknownCosts != summary.Calls+summary.Aggregates || input < 0 || output < 0 {
			return charge, false
		}
		cost := rate.EstimateMicros(input, output)
		if cost <= 0 {
			return charge, false
		}
		charge.EstimatedMicros = cost
	}
	return charge, true
}

func accountingUsage(a *domain.InferenceAccounting) *domain.Usage {
	if a == nil {
		return nil
	}
	return a.Usage
}
