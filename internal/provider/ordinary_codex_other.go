//go:build !linux

package provider

import (
	"context"

	"agentworkspace/internal/domain"
)

func prepareOrdinaryCodex(context.Context, *executableBinding, string, domain.RunRequest) (*ordinaryCodexLaunch, error) {
	return nil, ordinaryCodexUnavailable
}
