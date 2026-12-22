package provider

import (
	"context"

	"agentworkspace/internal/domain"
)

func (r *DriverRegistry) ProviderInstallations(ctx context.Context) ([]domain.ProviderInstallations, error) {
	out := []domain.ProviderInstallations{}
	drivers, err := r.entries()
	if err != nil {
		return nil, err
	}
	for _, d := range drivers {
		if d.selector == nil {
			continue
		}
		group, err := d.selector.Installations(ctx)
		if err != nil {
			return nil, err
		}
		if group.ID != "" {
			out = append(out, group)
		}
	}
	if r.productionRoot != "" {
		for _, group := range discoveryInstallations(ctx) {
			if _, found := r.lookup(group.ID); !found {
				out = append(out, group)
			}
		}
	}
	return out, ctx.Err()
}

func (r *DriverRegistry) BindProviderChoice(ctx context.Context, id string, choice domain.ProviderBinary) (domain.ProviderChoice, error) {
	d, err := r.active(id)
	if err != nil {
		return domain.ProviderChoice{}, err
	}
	if d.selector == nil {
		return domain.ProviderChoice{}, domain.Invalid
	}
	return d.selector.BindBinary(ctx, choice)
}

func (r *DriverRegistry) UseProviderChoices(choices map[string]domain.ProviderChoice) {
	drivers, _ := r.entries()
	for _, d := range drivers {
		if d.selector != nil {
			d.selector.UseBinary(choices[d.spec.ID])
		}
	}
}

func (r *DriverRegistry) ConfigureConnection(id string, model domain.ConnectionModel) {
	if d, err := r.active(id); err == nil && d.connection != nil {
		d.connection.ConfigureConnection(model)
	}
}

func (r *DriverRegistry) ConnectionObservation(status domain.ProviderStatus) *domain.RouteObservation {
	if d, ok := r.lookup(status.ID); ok && d.connection != nil {
		return d.connection.ConnectionObservation(status)
	}
	return nil
}

func (r *DriverRegistry) AccountAuthPresent(ctx context.Context, id, home string) bool {
	d, err := r.active(id)
	return err == nil && d.auth != nil && d.auth.AccountAuthPresent(ctx, home)
}

func (r *DriverRegistry) ReadQuota(ctx context.Context, id, home string) (domain.AccountQuota, error) {
	d, err := r.active(id)
	if err != nil {
		return domain.AccountQuota{}, err
	}
	if d.quota == nil {
		return domain.AccountQuota{Status: "unsupported"}, nil
	}
	return d.quota.ReadQuota(ctx, home)
}

func (r *DriverRegistry) AlternateModelCandidate(selection domain.ProviderSelection) func(string) bool {
	if d, ok := r.lookup(selection.ID); ok {
		if p, ok := d.driver.(domain.ModelAccountProvider); ok {
			return p.AlternateModelCandidate(selection)
		}
	}
	return nil
}

func (r *DriverRegistry) ActiveSteerTarget(id domain.ID, claim string) (domain.SteerTarget, bool) {
	drivers, _ := r.entries()
	for _, d := range drivers {
		if d.steerer == nil {
			continue
		}
		if target, ok := d.steerer.ActiveSteerTarget(id, claim); ok && target.Selection.ID == d.spec.ID {
			return target, true
		}
	}
	return domain.SteerTarget{}, false
}

func (r *DriverRegistry) Steer(ctx context.Context, req domain.SteerRequest) domain.SteerReceipt {
	if d, err := r.active(req.Target.Selection.ID); err == nil && d.steerer != nil {
		return d.steerer.Steer(ctx, req)
	}
	return domain.SteerReceipt{Outcome: domain.SteerRejected}
}

func (r *DriverRegistry) ReconcileSteer(ctx context.Context, req domain.SteerRequest) domain.SteerReceipt {
	if d, err := r.active(req.Target.Selection.ID); err == nil && d.steerer != nil {
		return d.steerer.ReconcileSteer(ctx, req)
	}
	return domain.SteerReceipt{Outcome: domain.SteerUnknown}
}

func (r *DriverRegistry) OpenTerminal(ctx context.Context, start domain.TerminalStart, callbacks domain.TerminalCallbacks) (domain.TerminalProcess, error) {
	d, err := r.active(start.ProviderID)
	if err != nil || d.terminal == nil {
		return nil, domain.Problem{Code: domain.Unavailable, Message: "所选人工终端不可用"}
	}
	return d.terminal.OpenTerminal(ctx, start, callbacks)
}

func (r *DriverRegistry) InspectTerminal(ctx context.Context, id string, lease domain.TerminalLease) (domain.ProcessState, error) {
	if d, ok := r.lookup(id); ok && d.terminal != nil {
		return d.terminal.InspectTerminal(ctx, lease)
	}
	if lease.Worker.PID > 1 && lease.Process.PID == 0 {
		return inspectNativeWorker(ctx, lease.Worker)
	}
	if lease.Process.PID > 1 && lease.Worker.PID == 0 {
		return r.Inspect(ctx, "", lease.Process)
	}
	return domain.ProcessMismatch, nil
}
