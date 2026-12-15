package provider

import (
	"agentworkspace/internal/domain"
	"agentworkspace/internal/usage"
)

type openCodeTokens struct {
	Input     *int64 `json:"input"`
	Output    *int64 `json:"output"`
	Reasoning int64  `json:"reasoning"`
	Cache     struct {
		Read  int64  `json:"read"`
		Write *int64 `json:"write"`
	} `json:"cache"`
}

func (t openCodeTokens) split() (domain.UsageTokens, bool) {
	if t.Input == nil || t.Output == nil || *t.Output < 0 || t.Reasoning < 0 {
		return domain.UsageTokens{}, false
	}
	tokens := domain.UsageTokens{Input: *t.Input, Output: *t.Output + t.Reasoning, CacheRead: t.Cache.Read}
	if t.Cache.Write != nil {
		tokens.CacheWrite = *t.Cache.Write
	}
	return tokens, usage.ValidTokens(tokens) && tokens != (domain.UsageTokens{})
}

func (a *acpConnection) recordPromptUsage(r *domain.ExecutionReceipt) {
	if a.session == "" || a.session != r.NativeSessionID || len(a.promptUsage) == 0 {
		return
	}
	var total *int64
	var raw openCodeTokens
	fields := acpFields{
		"inputTokens": &raw.Input, "outputTokens": &raw.Output, "thoughtTokens": &raw.Reasoning,
		"cachedReadTokens": &raw.Cache.Read, "cachedWriteTokens": &raw.Cache.Write, "totalTokens": &total,
	}
	if fields.UnmarshalJSON(a.promptUsage) != nil || total == nil {
		return
	}
	tokens, ok := raw.split()
	if !ok || tokens.Input+tokens.Output+tokens.CacheRead+tokens.CacheWrite != *total {
		return
	}
	r.Usage = &domain.Usage{InputTokens: *total - tokens.Output, CacheReadTokens: tokens.CacheRead, OutputTokens: tokens.Output}
	r.Accounting = &domain.InferenceAccounting{Usage: r.Usage, CacheWriteTokens: raw.Cache.Write, Complete: true}
}
