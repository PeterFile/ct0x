package provider

import (
	"encoding/json"
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

func acpParentMetadata(raw json.RawMessage) bool {
	if raw == nil {
		return true
	}
	var child json.RawMessage
	fields := acpFields{"opencode/child-session": &child}
	return fields.UnmarshalJSON(raw) == nil && child == nil
}

func (a *acpConnection) observeModelConfig(raw json.RawMessage) {
	options, _ := readACPConfig(raw, false)
	model := selectACPConfig(options, "model").current
	if a.model != model {
		a.model = model
		a.contextWindow = nil
	}
}

func (a *acpConnection) observeContextWindow(raw json.RawMessage) {
	a.contextWindow = nil
	if a.model == "" || strings.TrimSpace(a.model) != a.model {
		return
	}
	var used, size *int64
	fields := acpFields{"used": &used, "size": &size}
	if fields.UnmarshalJSON(raw) != nil || used == nil || size == nil || *used < 0 || *size <= 0 {
		return
	}
	a.contextWindow = &domain.ContextWindowObservation{
		NativeSessionID: a.session, Generation: a.generation, Model: a.model, Basis: domain.ContextWindowSampled,
		WindowTokens: *size, LatestTokens: used, ObservedAt: time.Now().UTC(),
	}
}
