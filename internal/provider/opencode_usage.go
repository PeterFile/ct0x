package provider

import (
	"encoding/json"
	"math"
	"strings"
	"time"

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

type openCodeStep struct {
	ID            string          `json:"id"`
	SessionID     string          `json:"sessionID"`
	Reason        string          `json:"reason"`
	Model         string          `json:"model"`
	ContextWindow int64           `json:"contextWindow"`
	Tokens        *openCodeTokens `json:"tokens"`
	Cost          json.RawMessage `json:"cost"`
}

type openCodeUsage struct {
	usage         *domain.Usage
	calls         []domain.UsageCall
	seen          map[string]bool
	cacheWrite    *int64
	aggregateOnly bool
}

func (a *openCodeEventAccumulator) finishStep(frame openCodeNDJSONFrame) error {
	var part openCodeStep
	if len(frame.Part) == 0 || json.Unmarshal(frame.Part, &part) != nil {
		return protocolError
	}
	if part.SessionID != "" && part.SessionID != a.sessionID {
		return nil
	}
	if part.Reason == "stop" || part.Reason == "end_turn" || part.Reason == "" {
		a.finishedStop = true
	}
	modelName := strings.TrimSpace(part.Model)
	if modelName == "" {
		modelName = a.defaultModel
	}
	if len(modelName) > 256 || strings.ContainsAny(modelName, "\r\n\t\x00?#@") || strings.Contains(modelName, "://") ||
		(a.hasClaim != nil && a.hasClaim(modelName)) {
		modelName = ""
	}
	var latest *int64
	if part.Tokens != nil {
		if a.sessionID == "" || frame.SessionID != a.sessionID {
			return nil
		}
		input, ok := a.addStep(part, modelName)
		if !ok {
			return nil
		}
		if input > 0 {
			latest = &input
		}
	}
	win := part.ContextWindow
	if win <= 0 {
		win = a.contextLimits[modelName]
	}
	if a.generation != "" && win > 0 && a.sessionID != "" && modelName != "" && (part.Tokens != nil || part.ContextWindow > 0) {
		a.contextWindow = &domain.ContextWindowObservation{
			NativeSessionID: a.sessionID, Generation: a.generation, Model: modelName,
			Basis: domain.ContextWindowSampled, WindowTokens: win, LatestTokens: latest, ObservedAt: time.Now().UTC(),
		}
	}
	return nil
}

func (a *openCodeUsage) addStep(part openCodeStep, model string) (int64, bool) {
	tokens, ok := part.Tokens.split()
	if !ok || a.seen[part.ID] {
		return 0, false
	}
	input := tokens.Input + tokens.CacheRead + tokens.CacheWrite
	if a.usage == nil {
		a.usage = &domain.Usage{}
		a.seen = make(map[string]bool)
		a.cacheWrite = new(int64)
	}
	if a.usage.InputTokens+a.usage.OutputTokens > math.MaxInt64-input-tokens.Output {
		return 0, false
	}
	a.seen[part.ID] = true
	a.usage.InputTokens += input
	a.usage.CacheReadTokens += tokens.CacheRead
	a.usage.OutputTokens += tokens.Output
	if part.Tokens.Cache.Write == nil {
		a.cacheWrite = nil
	} else if a.cacheWrite != nil {
		*a.cacheWrite += tokens.CacheWrite
	}
	if !nativeID.MatchString(part.ID) || a.cacheWrite == nil {
		a.aggregateOnly = true
		a.calls = nil
	}
	if !a.aggregateOnly {
		call := domain.UsageCall{Time: time.Now().UTC(), Model: model, UsageTokens: tokens, CostBasis: domain.UsageUnknown}
		var cost float64
		if json.Unmarshal(part.Cost, &cost) == nil && cost > 0 {
			call.CostUSD, call.CostBasis = &cost, domain.UsageEstimated
		}
		a.calls = append(a.calls, call)
	}
	return input, true
}

func (a *openCodeUsage) record(r *domain.ExecutionReceipt) {
	r.Usage, r.UsageCalls = a.usage, a.calls
	if len(a.calls) > 0 {
		first := a.calls[0]
		r.FirstCallUsage = &domain.Usage{InputTokens: first.Input + first.CacheRead + first.CacheWrite, CacheReadTokens: first.CacheRead, OutputTokens: first.Output}
	} else if a.usage != nil && a.cacheWrite != nil {
		r.Accounting = &domain.InferenceAccounting{Usage: a.usage, CacheWriteTokens: a.cacheWrite, Complete: true}
	}
}
