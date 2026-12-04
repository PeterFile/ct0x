package provider

import (
	"encoding/json"
	"time"

	"agentworkspace/internal/domain"
)

func modelEvidence(outcome domain.ModelOutcome) *domain.ProviderRunEvidence {
	return &domain.ProviderRunEvidence{Outcome: outcome, ObservedAt: time.Now().UTC()}
}

func codexModelFailure(raw json.RawMessage) domain.ModelOutcome {
	var reason string
	if json.Unmarshal(raw, &reason) == nil {
		switch reason {
		case "usageLimitExceeded", "rateLimitExceeded", "apiKeySpendLimitExceeded", "projectSpendLimitExceeded", "organizationSpendLimitExceeded":
			return domain.ModelRateLimited
		default:
			return ""
		}
	}
	var failures map[string]*struct{ HTTPStatusCode *int }
	if json.Unmarshal(raw, &failures) != nil || len(failures) != 1 {
		return ""
	}
	for kind, failure := range failures {
		if failure == nil {
			return ""
		}
		switch kind {
		case "httpConnectionFailed", "responseStreamConnectionFailed", "responseStreamDisconnected", "responseTooManyFailedAttempts":
			if code := failure.HTTPStatusCode; code != nil && *code == 429 {
				return domain.ModelRateLimited
			}
		}
		switch kind {
		case "httpConnectionFailed", "responseStreamConnectionFailed", "responseStreamDisconnected":
			if failure.HTTPStatusCode == nil {
				return domain.ModelNetworkFailure
			}
		}
	}
	return ""
}
