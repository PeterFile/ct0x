//go:build !linux && !darwin

package provider

import (
	"context"

	"agentworkspace/internal/domain"
)

func prepareOrdinaryCodex(context.Context, *executableBinding, string, domain.RunRequest) (*ordinaryCodexLaunch, error) {
	return nil, ordinaryCodexUnavailable
}
