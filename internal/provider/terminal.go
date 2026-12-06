package provider

import (
	"context"

	"agentworkspace/internal/domain"
)

var _ domain.TerminalDriver = (*Registry)(nil)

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

func (r *Registry) OpenTerminal(ctx context.Context, start domain.TerminalStart, callbacks domain.TerminalCallbacks) (domain.TerminalProcess, error) {
	if !start.TerminalSize.Valid() || callbacks.Bind == nil || callbacks.Output == nil || callbacks.Disconnected == nil {
		return nil, domain.Invalid
	}
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	d, ok := r.selected[start.ProviderID]
	if closed || !ok || d.production == nil || d.Transport != TransportPTY || d.install() != domain.InstallPresent {
		return nil, domain.Problem{Code: domain.Unavailable, Message: "所选人工终端运行器不可用"}
	}
	capsule, err := d.stage(ctx)
	if err != nil {
		return nil, err
	}
	return launchTerminal(ctx, capsule, start.TerminalSize, terminalLaunchCallbacks{TerminalCallbacks: callbacks})
}

func (r *Registry) InspectTerminal(ctx context.Context, lease domain.TerminalLease) (domain.ProcessState, error) {
	if lease.Worker.PID > 1 && lease.Process.PID == 0 {
		return r.InspectNativeWorker(ctx, lease.Worker)
	}
	if lease.Process.PID > 1 && lease.Worker.PID == 0 {
		return r.Inspect(ctx, lease.Process)
	}
	return domain.ProcessMismatch, nil
}
