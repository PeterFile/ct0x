package domain

import "time"

type ContextWindowBasis string

const (
	ContextWindowSampled   ContextWindowBasis = "sampled"
	ContextWindowEstimated ContextWindowBasis = "estimated"
)

type ContextWindowObservation struct {
	NativeSessionID string             `json:"native_session_id"`
	Generation      string             `json:"generation"`
	Model           string             `json:"model"`
	Basis           ContextWindowBasis `json:"basis"`
	WindowTokens    int64              `json:"window_tokens"`
	LatestTokens    *int64             `json:"latest_tokens,omitempty"`
	PeakTokens      *int64             `json:"peak_tokens,omitempty"`
	ObservedAt      time.Time          `json:"observed_at"`
}

type MonetaryCostBasis string

const (
	CostProviderReported       MonetaryCostBasis = "provider_reported"
	CostCLIEstimate            MonetaryCostBasis = "cli_estimate"
	CostRateEstimate           MonetaryCostBasis = "rate_estimate"
	CostSubscriptionEquivalent MonetaryCostBasis = "subscription_equivalent"
)

type MonetaryCost struct {
	Amount   string            `json:"amount"`
	Currency string            `json:"currency"`
	Basis    MonetaryCostBasis `json:"basis"`
}

type InferenceAccounting struct {
	Usage            *Usage        `json:"usage,omitempty"`
	CacheWriteTokens *int64        `json:"cache_write_tokens,omitempty"`
	ResponseIDs      []string      `json:"response_ids,omitempty"`
	Cost             *MonetaryCost `json:"cost,omitempty"`
	Complete         bool          `json:"complete"`
}
