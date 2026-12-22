package provider

import (
	"context"

	"agentworkspace/internal/domain"
)

type terminalAdapterDriver struct {
	*adapterDriver
}

var _ TerminalHost = (*terminalAdapterDriver)(nil)

type terminalLaunchCallbacks struct {
	domain.TerminalCallbacks
	bindAgent func(int, domain.TerminalLease) error
}

func (c terminalLaunchCallbacks) bind(pid int, lease domain.TerminalLease) error {
	if c.bindAgent != nil {
		return c.bindAgent(pid, lease)
	}
	return c.Bind(lease)
}

func (d *terminalAdapterDriver) OpenTerminal(ctx context.Context, start domain.TerminalStart, callbacks domain.TerminalCallbacks) (domain.TerminalProcess, error) {
	if !start.TerminalSize.Valid() || callbacks.Bind == nil || callbacks.Output == nil || callbacks.Disconnected == nil {
		return nil, domain.Invalid
	}
	d.mu.Lock()
	closed := d.closed
	d.mu.Unlock()
	if closed || start.ProviderID != d.ID || d.install() != domain.InstallPresent {
		return nil, domain.Problem{Code: domain.Unavailable, Message: "所选人工终端不可用"}
	}
	capsule, err := d.stage(ctx)
	if err != nil {
		return nil, err
	}
	return launchTerminal(ctx, capsule, start.TerminalSize, terminalLaunchCallbacks{TerminalCallbacks: callbacks})
}

func (d *terminalAdapterDriver) InspectTerminal(ctx context.Context, lease domain.TerminalLease) (domain.ProcessState, error) {
	if lease.Worker.PID > 1 && lease.Process.PID == 0 {
		return inspectNativeWorker(ctx, lease.Worker)
	}
	if lease.Process.PID > 1 && lease.Worker.PID == 0 {
		return d.Inspect(ctx, lease.Process)
	}
	return domain.ProcessMismatch, nil
}
