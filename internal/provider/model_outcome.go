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
		case "usageLimitExceeded":
			return domain.ModelQuotaExhausted
		case "apiKeySpendLimitExceeded":
			return domain.ModelKeySpendLimited
		case "projectSpendLimitExceeded":
			return domain.ModelProjectSpendLimited
		case "organizationSpendLimitExceeded":
			return domain.ModelOrganizationSpendLimited
		case "gatewaySpendLimitExceeded":
			return domain.ModelGatewaySpendLimited
		case "rateLimitExceeded":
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

func modelLimitReason(outcome domain.ModelOutcome) string {
	switch outcome {
	case domain.ModelRateLimited:
		return "模型请求被限流，请稍后重试"
	case domain.ModelQuotaExhausted:
		return "账号额度已用尽，请等待重置或切换账号"
	case domain.ModelCreditsExhausted:
		return "账号可用积分不足，请检查余额或切换账号"
	case domain.ModelKeySpendLimited:
		return "当前密钥已达到消费上限，请检查密钥的支出设置"
	case domain.ModelProjectSpendLimited:
		return "服务商项目已达到消费上限，请检查项目预算"
	case domain.ModelOrganizationSpendLimited:
		return "服务商组织已达到消费上限，请联系组织管理员"
	case domain.ModelGatewaySpendLimited:
		return "服务商网关已达到消费上限，请联系网关管理员"
	}
	return ""
}
