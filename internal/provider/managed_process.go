package provider

import (
	"context"
	"crypto/sha256"
	"errors"
	"sync"

	"agentworkspace/internal/domain"
)

type processClaim struct {
	claim     [32]byte
	cancel    chan struct{}
	interrupt func(context.Context) error
}

func newProcessClaim(token string) *processClaim {
	return &processClaim{claim: sha256.Sum256([]byte(token)), cancel: make(chan struct{})}
}

func cancelRequested(cancel <-chan struct{}) bool {
	select {
	case <-cancel:
		return true
	default:
		return false
	}
}

func (run *processClaim) stop(ctx context.Context) error {
	if run.interrupt != nil {
		return run.interrupt(ctx)
	}
	if !cancelRequested(run.cancel) {
		close(run.cancel)
	}
	return nil
}

type managedProcesses struct {
	runMu       sync.Mutex
	managedRuns map[domain.ProcessIdentity]*processClaim
	closed      bool
}

func newManagedProcesses() managedProcesses {
	return managedProcesses{managedRuns: make(map[domain.ProcessIdentity]*processClaim)}
}

func (p *managedProcesses) isClosed() bool {
	p.runMu.Lock()
	defer p.runMu.Unlock()
	return p.closed
}

func (p *managedProcesses) bindProcess(id domain.ProcessIdentity, run *processClaim, selection domain.ProviderSelection, event func(domain.ProviderEvent) error, receipt *domain.ExecutionReceipt) error {
	p.runMu.Lock()
	if p.closed {
		p.runMu.Unlock()
		return domain.Unavailable
	}
	if p.managedRuns[id] != nil {
		p.runMu.Unlock()
		return domain.Conflict
	}
	receipt.Process, p.managedRuns[id] = id, run
	p.runMu.Unlock()
	if event != nil {
		if err := event(domain.ProviderEvent{Process: &id, Selection: selection}); err != nil {
			return err
		}
	}
	if cancelRequested(run.cancel) {
		return errAdapterCancelRequested
	}
	return nil
}

func (p *managedProcesses) forget(id domain.ProcessIdentity, run *processClaim) {
	p.runMu.Lock()
	defer p.runMu.Unlock()
	if p.managedRuns[id] == run {
		delete(p.managedRuns, id)
	}
}

func (p *managedProcesses) Cancel(ctx context.Context, id domain.ProcessIdentity, claimToken string) error {
	return p.cancel(ctx, id, claimToken, inspectProcess)
}

func (p *managedProcesses) cancel(ctx context.Context, id domain.ProcessIdentity, claimToken string, inspect func(context.Context, domain.ProcessIdentity) (domain.ProcessState, error)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.runMu.Lock()
	run := p.managedRuns[id]
	if run == nil {
		p.runMu.Unlock()
		state, err := inspect(ctx, id)
		if err != nil || state == domain.ProcessAbsent {
			return err
		}
		return domain.PreconditionFailed
	}
	defer p.runMu.Unlock()
	if claimToken == "" || run.claim != sha256.Sum256([]byte(claimToken)) {
		return domain.PreconditionFailed
	}
	return run.stop(ctx)
}

func (p *managedProcesses) Close() error {
	p.runMu.Lock()
	defer p.runMu.Unlock()
	if p.closed {
		return nil
	}
	p.closed = true
	var err error
	for _, run := range p.managedRuns {
		err = errors.Join(err, run.stop(context.Background()))
	}
	return err
}
