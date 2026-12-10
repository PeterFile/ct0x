//go:build !linux && !darwin

package provider

import (
	"context"

	"agentworkspace/internal/domain"
)

func ordinaryPiIsolationAvailable() bool { return false }

func prepareOrdinaryPi(context.Context, *executableBinding, domain.RunRequest, []string, ordinaryPiSpec, nativePiOptions) (*ordinaryPiControl, error) {
	return nil, domain.Unavailable
}
