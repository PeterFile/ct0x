package provider

import (
	"context"

	"agentworkspace/internal/domain"
)

func terminalSandboxAvailable() bool { return offlineSandboxAvailable() }

func (l *terminalLaunch) start(ctx context.Context) (domain.TerminalProcess, error) {
	return l.startNative(ctx)
}
