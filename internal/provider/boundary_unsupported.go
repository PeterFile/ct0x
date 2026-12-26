//go:build !darwin && !linux

package provider

import (
	"os/exec"

	"agentworkspace/internal/domain"
)

func osBoundaryCapability() (domain.BoundaryEnforcement, string) {
	return domain.BoundaryUnavailable, "当前操作系统不支持原生执行边界隔离"
}

func applyOSBoundary(_ *exec.Cmd, _ normalizedBoundary, _ string) (boundaryResult, error) {
	enforcement, reason := osBoundaryCapability()
	return boundaryResult{Enforcement: enforcement, Reason: reason}, nil
}
