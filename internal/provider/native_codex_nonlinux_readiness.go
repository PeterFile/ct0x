//go:build !linux && !darwin

package provider

import (
	"context"

	"agentworkspace/internal/domain"
)

func codexInstalledNativeReadiness(_ context.Context, version, path, _ string) *domain.NativeExecutionReadiness {
	return codexNativeReadiness(version, path)
}
