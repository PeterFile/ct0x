//go:build !linux && !darwin

package provider

import (
	"context"

	"agentworkspace/internal/domain"
)

func (*Provider) SupportsNativeExecution(string) bool {
	return false
}

func (*Provider) InspectNativeWorker(context.Context, domain.NativeWorkerIdentity) (domain.ProcessState, error) {
	return "", domain.Unavailable
}
