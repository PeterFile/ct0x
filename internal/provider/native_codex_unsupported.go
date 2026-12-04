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

func codexNativeReadiness(string, string) *domain.NativeExecutionReadiness {
	return nil
}

func prepareNativeCodex(context.Context, domain.ProviderSelection, string, domain.RunRequest) (nativeCodexRun, error) {
	return nil, domain.Unavailable
}
