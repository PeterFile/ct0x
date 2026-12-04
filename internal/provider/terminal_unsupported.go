//go:build !darwin && (!linux || (!amd64 && !arm64))

package provider

import (
	"context"

	"agentworkspace/internal/domain"
)

func terminalSandboxAvailable() bool { return false }

func launchTerminal(context.Context, offlineCapsule, domain.TerminalSize, domain.TerminalCallbacks) (domain.TerminalProcess, error) {
	return nil, domain.Unavailable
}
