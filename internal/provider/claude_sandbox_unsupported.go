//go:build !darwin && !linux

package provider

import (
	"agentworkspace/internal/domain"
)

func buildClaudeSandboxCommand(claudeSandboxSpec) (claudeSandboxLaunch, error) {
	return claudeSandboxLaunch{}, domain.Unavailable
}
