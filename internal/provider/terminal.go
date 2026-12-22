package provider

import (
	"context"

	"agentworkspace/internal/domain"
)

const terminalBlockSize = 4096

type terminalAdapterDriver struct {
	*adapterDriver
}

var _ TerminalHost = (*terminalAdapterDriver)(nil)

type terminalLaunch struct {
	domain.TerminalCallbacks
	driver       *adapterDriver
	request      domain.RunRequest
	size         domain.TerminalSize
	prepareInput func(domain.RunRequest) error
	bindAgent    func(int, domain.TerminalLease) error
}

func (l *terminalLaunch) command(ctx context.Context, slave string) (*adapterCommand, error) {
	plan, err := l.driver.command(ctx, l.request, &adapterTerminal{size: l.size, slave: slave})
	if err != nil {
		return nil, err
	}
	if l.prepareInput != nil {
		if err := l.prepareInput(plan.request); err != nil {
			plan.revoke()
			plan.cleanup()
			return nil, err
		}
	}
	return plan, nil
}

func (l *terminalLaunch) bind(pid int, lease domain.TerminalLease) error {
	var err error
	if l.bindAgent != nil {
		err = l.bindAgent(pid, lease)
	} else {
		err = l.Bind(lease)
	}
	if err != nil {
		return err
	}
	l.driver.mu.Lock()
	closed := l.driver.closed
	l.driver.mu.Unlock()
	if closed || l.driver.install() != domain.InstallPresent {
		return domain.Unavailable
	}
	return nil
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
	launch := terminalLaunch{driver: d.adapterDriver, request: domain.RunRequest{ProviderID: start.ProviderID},
		size: start.TerminalSize, TerminalCallbacks: callbacks}
	return launch.start(ctx)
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
