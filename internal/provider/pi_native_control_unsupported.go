//go:build !linux && !darwin

package provider

import (
	"context"

	"agentworkspace/internal/domain"
)

type nativePiOptions struct{}

func nativePiCandidate(*executableBinding) bool { return false }

func nativePiAccount(*executableBinding, domain.RunRequest) (piAccountBinding, error) {
	return piAccountBinding{}, domain.Unavailable
}

func nativePiReadiness(*executableBinding) *domain.NativeExecutionReadiness {
	return &domain.NativeExecutionReadiness{Reason: "此系统未启用 Pi 原生执行"}
}

func prepareNativePi(context.Context, *Provider, *piRun, domain.RunRequest, piAccountBinding, nativePiOptions) (nativePiRun, error) {
	return nil, domain.Unavailable
}
