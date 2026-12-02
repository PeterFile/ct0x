package platform

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"agentworkspace/internal/domain"
)

func (s *Service) Providers(ctx context.Context) ([]domain.ProviderStatus, error) {
	s.probeMu.Lock()
	statuses := append([]domain.ProviderStatus{}, s.providers...)
	s.probeMu.Unlock()
	if len(statuses) == 0 {
		return statuses, nil
	}
	return view(ctx, s, func(r domain.Reader) ([]domain.ProviderStatus, error) {
		for i, status := range statuses {
			if status.Install == domain.InstallPresent && status.Selection().Bound() {
				var err error
				statuses[i], err = r.ProviderSnapshot(status.Selection())
				if err != nil {
					return nil, err
				}
			}
		}
		return statuses, nil
	})
}

func (s *Service) ReprobeProviders(ctx context.Context) ([]domain.ProviderStatus, error) {
	s.reprobeMu.Lock()
	defer s.reprobeMu.Unlock()
	statuses, err := s.provider.Probe(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.db.Update(ctx, func(tx domain.Transaction) error {
		for i := range statuses {
			status := &statuses[i]
			status.Connectivity, status.ConnectivityEvidence = domain.ConnectivityUnchecked, nil
			status.Trust, status.TrustObservedAt = domain.TrustedLocal, nil
			status.Capabilities.Sandbox = false
			if status.Capabilities != (domain.AdapterCapabilities{}) {
				status.CapabilityObservedAt = &status.CheckedAt
			}
			key := status.Selection()
			if status.Install != domain.InstallPresent || !key.Bound() {
				continue
			}
			prior, err := tx.ProviderSnapshot(key)
			if err == nil {
				status.Connectivity, status.ConnectivityEvidence = prior.Connectivity, prior.ConnectivityEvidence
				status.Trust, status.TrustObservedAt = prior.Trust, prior.TrustObservedAt
				status.Capabilities = mergeCapabilities(status.Capabilities, prior.Capabilities)
				if prior.CapabilityObservedAt != nil && (status.CapabilityObservedAt == nil || prior.CapabilityObservedAt.After(*status.CapabilityObservedAt)) {
					status.CapabilityObservedAt = prior.CapabilityObservedAt
				}
			} else if !errors.Is(err, domain.NotFound) {
				return err
			}
			if err := tx.SaveProviderSnapshot(*status); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	s.probeMu.Lock()
	s.providers = statuses
	s.probeMu.Unlock()
	s.events.Publish(domain.Event{Type: domain.EventProvider, At: now()})
	return s.Providers(ctx)
}

func mergeCapabilities(a, b domain.AdapterCapabilities) domain.AdapterCapabilities {
	return domain.AdapterCapabilities{
		Resume: a.Resume || b.Resume, AppendInput: a.AppendInput || b.AppendInput, MCP: a.MCP || b.MCP,
		Compact: a.Compact || b.Compact, Usage: a.Usage || b.Usage, Sandbox: a.Sandbox || b.Sandbox,
	}
}

type providerRunBinding struct {
	selection domain.ProviderSelection
	process   domain.ProcessIdentity
	mcp       atomic.Bool
}

func (s *Service) bindProviderRun(job run, e domain.ProviderEvent) {
	if e.Process == nil {
		return
	}
	if e.Selection.ID == job.member.ProviderID && e.Selection.Bound() {
		s.providerRuns.Store(job.turn.ClaimToken, &providerRunBinding{selection: e.Selection, process: *e.Process})
	} else {
		s.providerRuns.Delete(job.turn.ClaimToken)
	}
}

func (s *Service) observeProviderRun(tx domain.Transaction, events *[]domain.Event, job run, receipt domain.ExecutionReceipt, native string) error {
	if receipt.Process.PID <= 1 || receipt.Provider == nil || receipt.Provider.Selection.ID != job.member.ProviderID {
		return nil
	}
	binding, found := s.providerRuns.Load(job.turn.ClaimToken)
	caps := domain.AdapterCapabilities{
		Usage:  receipt.Usage != nil || receipt.FirstCallUsage != nil,
		Resume: receipt.State == domain.RunSucceeded && native != "" && receipt.NativeSessionID == native,
	}
	if found {
		run := binding.(*providerRunBinding)
		caps.MCP = run.process == receipt.Process && run.selection == receipt.Provider.Selection && run.mcp.Load()
	}
	return observeProvider(tx, events, *receipt.Provider, caps)
}

func observeProvider(tx domain.Transaction, events *[]domain.Event, evidence domain.ProviderRunEvidence, caps domain.AdapterCapabilities) error {
	if !evidence.Selection.Bound() || evidence.ObservedAt.IsZero() {
		return nil
	}
	status, err := tx.ProviderSnapshot(evidence.Selection)
	if errors.Is(err, domain.NotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	at := evidence.ObservedAt
	before := status
	var connectivity domain.ConnectivityState
	switch evidence.Outcome {
	case domain.ModelResponse:
		connectivity = domain.ConnectivityAvailable
	case domain.ModelNetworkFailure:
		connectivity = domain.ConnectivityUnavailable
	case domain.ModelRateLimited:
		connectivity = domain.ConnectivityLimited
	}
	if connectivity != "" && (status.ConnectivityEvidence == nil || at.After(status.ConnectivityEvidence.ObservedAt)) {
		status.Connectivity = connectivity
		status.ConnectivityEvidence = &domain.ProviderConnectivityEvidence{Outcome: evidence.Outcome, ObservedAt: at}
	}
	switch evidence.Trust {
	case domain.ProviderSandbox, domain.TrustedLocal:
		caps.Sandbox = evidence.Trust == domain.ProviderSandbox
		if newerObservation(at, status.TrustObservedAt) {
			status.Trust, status.TrustObservedAt = evidence.Trust, &at
		}
	}
	if caps != (domain.AdapterCapabilities{}) {
		status.Capabilities = mergeCapabilities(status.Capabilities, caps)
		if newerObservation(at, status.CapabilityObservedAt) {
			status.CapabilityObservedAt = &at
		}
	}
	if status == before {
		return nil
	}
	if err := tx.SaveProviderSnapshot(status); err != nil {
		return err
	}
	emit(events, domain.EventProvider, domain.Scope{}, domain.ID(status.ID))
	return nil
}

func newerObservation(at time.Time, prior *time.Time) bool {
	return prior == nil || at.After(*prior)
}
