//go:build !darwin && !linux

package provider

import (
	"context"

	"agentworkspace/internal/domain"
)

func probeOpenCodeVersionOffline(context.Context, string, *executableBinding) string {
	return ""
}

func (p *Provider) runOpenCodePlatform(context.Context, domain.ProviderSelection, *executableBinding, openCodeHostConfig, domain.RunRequest, func(domain.ProviderEvent) error, *openCodeProbe) (domain.ExecutionReceipt, error) {
	return domain.ExecutionReceipt{State: domain.RunNotStarted}, domain.Unavailable
}
