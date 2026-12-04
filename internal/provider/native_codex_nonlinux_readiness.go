//go:build !linux

package provider

import (
	"context"

	"agentworkspace/internal/domain"
)

func codexInstalledNativeReadiness(_ context.Context, version, path string) *domain.NativeExecutionReadiness {
	return codexNativeReadiness(version, path)
}
