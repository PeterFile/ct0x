package provider

import (
	"strings"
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

func (u *piCallUsage) call(state piState) (domain.UsageCall, bool) {
	if u == nil || u.Input == nil || u.Output == nil || u.CacheRead == nil || u.CacheWrite == nil {
		return domain.UsageCall{}, false
	}
	tokens := domain.UsageTokens{Input: *u.Input, Output: *u.Output, CacheRead: *u.CacheRead, CacheWrite: *u.CacheWrite}
	if !usage.ValidTokens(tokens) || tokens == (domain.UsageTokens{}) {
		return domain.UsageCall{}, false
	}
	call := domain.UsageCall{Model: state.Model.ID, Time: time.Now().UTC(), UsageTokens: tokens, CostBasis: domain.UsageUnknown}
	if cost := state.Model.Cost.Estimate(tokens, u.CacheWrite1h, u.Cost.Total); cost != nil {
		call.CostBasis, call.CostUSD = domain.UsageEstimated, cost
		if state.Model.API == "openai-codex-responses" && strings.HasPrefix(state.Model.BaseURL, "https://chatgpt.com/") {
			call.CostBasis = domain.UsageSubscription
		}
	}
	return call, true
}
