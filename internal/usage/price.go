package usage

import (
	"math"
	"strconv"

	"agentworkspace/internal/domain"
)

type Rates struct {
	Input, Output, CacheRead, CacheWrite, CacheWrite1h float64
}

type Price struct {
	Rates
	Tiers []struct {
		InputTokensAbove int64
		Rates
	}
}

func (p Price) At(prompt int64) Rates {
	flat, above := p.Rates, int64(-1)
	for _, t := range p.Tiers {
		if prompt > t.InputTokensAbove && t.InputTokensAbove > above {
			flat, above = t.Rates, t.InputTokensAbove
		}
	}
	return flat
}

func (p Rates) CostSplit(t domain.UsageTokens, cacheWrite1h int64) float64 {
	cacheWrite1h = min(max(cacheWrite1h, 0), max(t.CacheWrite, 0))
	hour := p.CacheWrite1h
	if hour <= 0 {
		hour = p.CacheWrite
	}
	return (float64(t.Input)*p.Input + float64(t.Output)*p.Output +
		float64(t.CacheRead)*p.CacheRead + float64(t.CacheWrite-cacheWrite1h)*p.CacheWrite +
		float64(cacheWrite1h)*hour) / 1e6
}

func (p Price) Estimate(t domain.UsageTokens, cacheWrite1h int64, reported *float64) *float64 {
	if reported != nil && validCost(*reported) && *reported > 0 {
		return reported
	}
	f := p.At(t.Input + t.CacheRead + t.CacheWrite)
	if f.Input < 0 || f.Output < 0 || f.CacheRead < 0 || f.CacheWrite < 0 || f.CacheWrite1h < 0 {
		return nil
	}
	cost := f.CostSplit(t, cacheWrite1h)
	if cost <= 0 || !validCost(cost) {
		return nil
	}
	return &cost
}

func validCost(amount float64) bool {
	return amount >= 0 && !math.IsNaN(amount) && !math.IsInf(amount, 0)
}

func receiptCost(cost *domain.MonetaryCost) (domain.UsageCostBasis, *float64) {
	if cost == nil || cost.Currency != "USD" {
		return domain.UsageUnknown, nil
	}
	amount, err := strconv.ParseFloat(cost.Amount, 64)
	if err != nil || !validCost(amount) {
		return domain.UsageUnknown, nil
	}
	switch cost.Basis {
	case domain.CostProviderReported:
		return domain.UsageActual, &amount
	case domain.CostRateEstimate, domain.CostCLIEstimate:
		return domain.UsageEstimated, &amount
	case domain.CostSubscriptionEquivalent:
		return domain.UsageSubscription, &amount
	}
	return domain.UsageUnknown, nil
}
