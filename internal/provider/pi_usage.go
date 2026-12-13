package provider

import (
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/usage"
)

type piCallKey struct {
	responseID, timestamp string
	tokens                domain.UsageTokens
}

type piCallUsage struct {
	Input, Output, CacheRead, CacheWrite *int64
	CacheWrite1h                         int64
	Cost                                 struct{ Total *float64 }
}

func (u *piCallUsage) call(model string, price usage.Price) (domain.UsageCall, bool) {
	if u == nil || u.Input == nil || u.Output == nil || u.CacheRead == nil || u.CacheWrite == nil {
		return domain.UsageCall{}, false
	}
	tokens := domain.UsageTokens{Input: *u.Input, Output: *u.Output, CacheRead: *u.CacheRead, CacheWrite: *u.CacheWrite}
	if !usage.ValidTokens(tokens) || tokens == (domain.UsageTokens{}) {
		return domain.UsageCall{}, false
	}
	call := domain.UsageCall{Model: model, Time: time.Now().UTC(), UsageTokens: tokens, CostBasis: domain.UsageUnknown}
	if cost := price.Estimate(tokens, u.CacheWrite1h, u.Cost.Total); cost != nil {
		call.CostBasis, call.CostUSD = domain.UsageEstimated, cost
	}
	return call, true
}
