package platform

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strings"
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
			var err error
			if status.Install == domain.InstallPresent && status.Selection().Bound() {
				statuses[i], err = r.ProviderSnapshot(status.Selection())
				if err == nil {
					err = mergeProviderSnapshots(r, &statuses[i], status.DiscoveredExecutableIdentity)
				}
			} else {
				statuses[i], err = r.ProviderObservation(status.ID)
			}
			if err != nil {
				return nil, err
			}
			statuses[i].DriverSpec = status.DriverSpec.Clone()
			statuses[i].MCPToolRoute = s.supportsMCPTools(status)
			if observer, ok := s.provider.(connectionObserver); ok && status.ID == "pi" {
				statuses[i].PiRoute = observer.ConnectionObservation(statuses[i])
			}
		}
		return statuses, nil
	})
}

func (s *Service) supportsMCPTools(status domain.ProviderStatus) bool {
	base, ok := strings.CutSuffix(s.cfg.MCPURL, domain.MemberMCPPath)
	return status.Install == domain.InstallPresent && status.MCPToolRoute && ok && base != ""
}

func (s *Service) ReprobeProviders(ctx context.Context) ([]domain.ProviderStatus, error) {
	s.reprobeMu.Lock()
	defer s.reprobeMu.Unlock()
	return s.reprobeProviders(ctx, "")
}

type providerInstaller interface {
	ProviderInstallations(context.Context) ([]domain.ProviderInstallations, error)
	BindProviderChoice(context.Context, string, domain.ProviderBinary) (domain.ProviderChoice, error)
	UseProviderChoices(map[string]domain.ProviderChoice)
	ProbeProvider(context.Context, string) (domain.ProviderStatus, error)
}

type connectionObserver interface {
	ConnectionObservation(domain.ProviderStatus) *domain.PiRouteObservation
}

type connectionSelector interface {
	providerInstaller
	ConfigureConnection(string, domain.PiModel)
}

func (s *Service) ProviderInstallations(ctx context.Context) ([]domain.ProviderInstallations, error) {
	if adapter, ok := s.provider.(providerInstaller); ok {
		return adapter.ProviderInstallations(ctx)
	}
	return []domain.ProviderInstallations{}, nil
}

func (s *Service) SelectProviderBinary(ctx context.Context, id string, choice domain.ProviderBinary, m domain.Mutation) (domain.ProviderBinary, error) {
	adapter, ok := s.provider.(providerInstaller)
	if !ok {
		return domain.ProviderBinary{}, domain.Unavailable
	}
	s.reprobeMu.Lock()
	defer s.reprobeMu.Unlock()
	bound, validation := adapter.BindProviderChoice(ctx, id, choice)
	unchecked := domain.ProviderStatus{
		DriverSpec: s.providerStatus(id).DriverSpec, Path: bound.Path, Version: bound.Version,
		Install: domain.InstallUnchecked, Account: domain.AccountUnknown, Connectivity: domain.ConnectivityUnchecked, Trust: domain.TrustedLocal,
		Evidence: "提供方选择已保存，尚未完成检测",
	}
	unchecked.ID = id
	if bound.Path != "" {
		unchecked.Install = domain.InstallPresent
	}
	changed := false
	var choices map[string]domain.ProviderChoice
	out, err := mutate(ctx, s, "select_provider_binary", domain.LocalUser, domain.ID(id), m, func(tx domain.Transaction, events *[]domain.Event) (domain.ProviderBinary, error) {
		if validation != nil {
			return domain.ProviderBinary{}, validation
		}
		if err := tx.SaveProviderChoice(id, bound); err != nil {
			return domain.ProviderBinary{}, err
		}
		if id == "pi" {
			prior, err := tx.ProviderObservation(id)
			if err != nil && !errors.Is(err, domain.NotFound) {
				return domain.ProviderBinary{}, err
			}
			unchecked.PiModel = prior.PiModel
		}
		if err := tx.SaveProviderObservation(unchecked); err != nil {
			return domain.ProviderBinary{}, err
		}
		var err error
		choices, err = tx.ProviderChoices()
		if err != nil {
			return domain.ProviderBinary{}, err
		}
		s.probeMu.Lock()
		changed = true
		emit(events, domain.EventProvider, domain.Scope{}, domain.ID(id))
		return choice, nil
	})
	if changed {
		if err == nil {
			adapter.UseProviderChoices(choices)
			s.setProviderStatusLocked(unchecked)
		}
		s.probeMu.Unlock()
	}
	if err != nil {
		return out, err
	}
	if !changed {
		status := s.providerStatus(id)
		if status.ID == "" || !status.CheckedAt.IsZero() || status.Path != out.Path || status.Version != out.Version {
			return out, nil
		}
	}

	s.probeProviderSelection(ctx, id)
	return out, nil
}

func (s *Service) SelectPiModel(ctx context.Context, choice domain.PiModel, m domain.Mutation) (domain.PiModel, error) {
	adapter, ok := s.provider.(connectionSelector)
	if !ok {
		return domain.PiModel{}, domain.Unavailable
	}
	s.reprobeMu.Lock()
	defer s.reprobeMu.Unlock()
	prior := s.providerStatus("pi")
	unchecked := domain.ProviderStatus{DriverSpec: prior.DriverSpec, Path: prior.Path, Version: prior.Version, Install: prior.Install,
		PiModel: choice, Account: domain.AccountUnknown, Connectivity: domain.ConnectivityUnchecked, Trust: domain.TrustedLocal,
		Evidence: "Pi 模型选择已保存，尚未完成检测"}
	unchecked.ID = "pi"
	if unchecked.Install == "" {
		unchecked.Install = domain.InstallUnchecked
	}
	changed := false
	out, err := mutate(ctx, s, "select_pi_model", domain.LocalUser, "pi", m, func(tx domain.Transaction, events *[]domain.Event) (domain.PiModel, error) {
		if choice != (domain.PiModel{}) && !choice.Valid() {
			return domain.PiModel{}, domain.Problem{Code: domain.Invalid, Message: "请同时填写有效的 Pi 厂商和模型 ID"}
		}
		if err := tx.SaveProviderObservation(unchecked); err != nil {
			return domain.PiModel{}, err
		}
		s.probeMu.Lock()
		changed = true
		emit(events, domain.EventProvider, domain.Scope{}, "pi")
		return choice, nil
	})
	if changed {
		if err == nil {
			adapter.ConfigureConnection("pi", out)
			s.setProviderStatusLocked(unchecked)
		}
		s.probeMu.Unlock()
	}
	if err != nil {
		return out, err
	}
	if changed || (prior.ID == "pi" && prior.CheckedAt.IsZero() && prior.PiModel == out) {
		s.probeProviderSelection(ctx, "pi")
	}
	return out, nil
}

func (s *Service) probeProviderSelection(ctx context.Context, id string) {
	probeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
	defer cancel()
	if _, err := s.reprobeProviders(probeCtx, id); err != nil {
		slog.Warn("已保存提供方选择，重新检测未完成", "provider", id, "error", err)
	}
}

func (s *Service) setProviderStatusLocked(status domain.ProviderStatus) {
	if i := slices.IndexFunc(s.providers, func(prior domain.ProviderStatus) bool { return prior.ID == status.ID }); i >= 0 {
		s.providers[i] = status
	} else {
		s.providers = append(s.providers, status)
	}
}

func (s *Service) reprobeProviders(ctx context.Context, id string) ([]domain.ProviderStatus, error) {
	adapter, selectable := s.provider.(providerInstaller)
	if selectable && id == "" {
		connector, supportsPiModel := adapter.(connectionSelector)
		var model domain.PiModel
		choices, err := view(ctx, s, func(r domain.Reader) (map[string]domain.ProviderChoice, error) {
			if supportsPiModel {
				prior, err := r.ProviderObservation("pi")
				if err != nil && !errors.Is(err, domain.NotFound) {
					return nil, err
				}
				model = prior.PiModel
			}
			return r.ProviderChoices()
		})
		if err != nil {
			return nil, err
		}
		adapter.UseProviderChoices(choices)
		if supportsPiModel {
			connector.ConfigureConnection("pi", model)
		}
	}
	var statuses []domain.ProviderStatus
	var err error
	if id == "" {
		statuses, err = s.provider.Probe(ctx)
	} else {
		var status domain.ProviderStatus
		status, err = adapter.ProbeProvider(ctx, id)
		statuses = []domain.ProviderStatus{status}
	}
	if err != nil {
		return nil, err
	}
	if err := s.db.Update(ctx, func(tx domain.Transaction) error {
		for i := range statuses {
			status := &statuses[i]
			status.Connectivity, status.ConnectivityEvidence = domain.ConnectivityUnchecked, nil
			status.Trust, status.TrustObservedAt = domain.TrustedLocal, nil
			status.ObservedCapabilities.Sandbox = false
			status.ObservedCapabilities.PromptCacheKey = false
			if status.ObservedCapabilities != (domain.AdapterCapabilities{}) {
				status.CapabilityObservedAt = &status.CheckedAt
			}
			if err := tx.SaveProviderObservation(*status); err != nil {
				return err
			}
			if status.Install != domain.InstallPresent || !status.Selection().Bound() {
				continue
			}
			if err := mergeProviderSnapshots(tx, status, status.ExecutableIdentity, status.DiscoveredExecutableIdentity); err != nil {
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
	if id == "" {
		s.providers = statuses
	} else {
		s.setProviderStatusLocked(statuses[0])
	}
	s.probeMu.Unlock()
	s.events.Publish(domain.Event{Type: domain.EventProvider, At: now()})
	s.wakeScheduler()
	return s.Providers(ctx)
}

func mergeProviderSnapshots(r domain.Reader, status *domain.ProviderStatus, executableIdentities ...string) error {
	key := status.Selection()
	for _, identity := range executableIdentities {
		if identity == "" {
			continue
		}
		key.ExecutableIdentity = identity
		prior, err := r.ProviderSnapshot(key)
		if errors.Is(err, domain.NotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if status.ID == "pi" && prior.PiLastRun != nil && (status.PiLastRun == nil || prior.PiLastRun.ObservedAt.After(status.PiLastRun.ObservedAt)) {
			status.PiLastRun = prior.PiLastRun
		}
		if prior.PiConfigRevision == status.PiConfigRevision && prior.ConnectivityEvidence != nil && prior.PiModel == status.PiModel && prior.PiResolvedModel == status.PiResolvedModel &&
			(status.ID != "pi" || status.PiResolvedModel.Valid()) &&
			(status.ConnectivityEvidence == nil || prior.ConnectivityEvidence.ObservedAt.After(status.ConnectivityEvidence.ObservedAt)) {
			status.Connectivity, status.ConnectivityEvidence = prior.Connectivity, prior.ConnectivityEvidence
		}
		if prior.TrustObservedAt != nil && newerObservation(*prior.TrustObservedAt, status.TrustObservedAt) {
			status.Trust, status.TrustObservedAt = prior.Trust, prior.TrustObservedAt
		}
		status.ObservedCapabilities = mergeCapabilities(status.ObservedCapabilities, prior.ObservedCapabilities)
		if status.ID == "pi" {
			if (status.ExecutableIdentity == "" || status.ExecutableIdentity == identity) &&
				status.PiResolvedModel.Valid() && status.PiResolvedModel == prior.PiResolvedModel &&
				status.PiAccountProvider == prior.PiAccountProvider && prior.PiConfigRevision == status.PiConfigRevision {
				status.ObservedCapabilities.PromptCacheKey = prior.ObservedCapabilities.PromptCacheKey
			}
		} else if (status.ExecutableIdentity == "" || status.ExecutableIdentity == identity) &&
			prior.CapabilityObservedAt != nil && newerObservation(*prior.CapabilityObservedAt, status.CapabilityObservedAt) {
			status.ObservedCapabilities.PromptCacheKey = prior.ObservedCapabilities.PromptCacheKey
		}
		status.ObservedCapabilities.Sandbox = status.TrustObservedAt != nil && status.Trust.Sandboxed()
		if prior.CapabilityObservedAt != nil && newerObservation(*prior.CapabilityObservedAt, status.CapabilityObservedAt) {
			status.CapabilityObservedAt = prior.CapabilityObservedAt
		}
	}
	return nil
}

func mergeCapabilities(a, b domain.AdapterCapabilities) domain.AdapterCapabilities {
	return domain.AdapterCapabilities{
		Resume: a.Resume || b.Resume, AppendInput: a.AppendInput || b.AppendInput, MCP: a.MCP || b.MCP,
		Compact: a.Compact || b.Compact, Usage: a.Usage || b.Usage, ContextWindow: a.ContextWindow || b.ContextWindow, Sandbox: a.Sandbox, PromptCacheKey: a.PromptCacheKey,
	}
}

type providerRunBinding struct {
	selection      domain.ProviderSelection
	process        domain.ProcessIdentity
	ordinaryKernel bool
	mcp            atomic.Bool
}

func (s *Service) bindProviderRun(job run, e domain.ProviderEvent, ordinaryKernel bool) {
	if e.Process == nil {
		return
	}
	if e.Selection.ID == job.member.ProviderID && e.Selection.Bound() {
		s.providerRuns.Store(job.turn.ClaimToken, &providerRunBinding{selection: e.Selection, process: *e.Process, ordinaryKernel: ordinaryKernel})
	} else {
		s.providerRuns.Delete(job.turn.ClaimToken)
	}
}

func (s *Service) observeProviderRun(tx domain.Transaction, events *[]domain.Event, job run, settledState domain.RunState, receipt domain.ExecutionReceipt, native string) error {
	if job.node != nil && job.node.ID != s.defaultNode {
		return nil
	}
	if receipt.Process.PID <= 1 || receipt.Provider == nil || receipt.Provider.Selection.ID != job.member.ProviderID {
		return nil
	}
	caps := domain.AdapterCapabilities{
		Usage:         receipt.Usage != nil || receipt.FirstCallUsage != nil,
		ContextWindow: settledState == domain.RunSucceeded && receipt.ContextWindow != nil,
		Resume:        receipt.State == domain.RunSucceeded && native != "" && receipt.NativeSessionID == native,
	}
	if binding, found := s.providerRuns.Load(job.turn.ClaimToken); found && settledState == domain.RunSucceeded {
		bound := binding.(*providerRunBinding)
		caps.MCP = bound.process == receipt.Process && bound.selection == receipt.Provider.Selection && bound.mcp.Load()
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
	if status.ID == "pi" && evidence.PiModel.Valid() && evidence.PiAccountProvider == evidence.PiModel.Provider && evidence.Outcome == domain.ModelResponse && (status.PiLastRun == nil || at.After(status.PiLastRun.ObservedAt)) {
		status.PiLastRun = &evidence
	}
	modelMatches := status.PiConfigRevision == evidence.PiConfigRevision && status.PiResolvedModel == evidence.PiModel && status.PiAccountProvider == evidence.PiAccountProvider
	verifiedPiModel := status.ID == "pi" && modelMatches && evidence.PiModel.Valid() && evidence.PiAccountProvider == evidence.PiModel.Provider
	var connectivity domain.ConnectivityState
	switch {
	case evidence.Outcome == domain.ModelResponse:
		connectivity = domain.ConnectivityAvailable
	case evidence.Outcome == domain.ModelNetworkFailure:
		connectivity = domain.ConnectivityUnavailable
	case evidence.Outcome == domain.ModelRateLimited || evidence.Outcome.Exhausted():
		connectivity = domain.ConnectivityLimited
	}
	if connectivity != "" && modelMatches && (status.ID != "pi" || verifiedPiModel) &&
		(status.ConnectivityEvidence == nil || at.After(status.ConnectivityEvidence.ObservedAt)) {
		status.Connectivity = connectivity
		status.ConnectivityEvidence = &domain.ProviderConnectivityEvidence{Outcome: evidence.Outcome, ObservedAt: at, ResetsAt: evidence.ResetsAt}
	}
	sandboxObserved := false
	switch evidence.Trust {
	case domain.ProviderSandbox, domain.OSKernelSandbox, domain.TrustedLocal:
		if newerObservation(at, status.TrustObservedAt) {
			status.Trust, status.TrustObservedAt = evidence.Trust, &at
			sandboxObserved = status.ObservedCapabilities.Sandbox != evidence.Trust.Sandboxed()
			status.ObservedCapabilities.Sandbox = evidence.Trust.Sandboxed()
		}
	}
	cacheEligible := status.ID != "pi" || verifiedPiModel
	cacheObserved := cacheEligible && evidence.PromptCacheKeyApplied != nil && newerObservation(at, status.CapabilityObservedAt)
	if cacheObserved {
		status.ObservedCapabilities.PromptCacheKey = *evidence.PromptCacheKeyApplied
	}
	if caps != (domain.AdapterCapabilities{}) || sandboxObserved || cacheObserved {
		status.ObservedCapabilities = mergeCapabilities(status.ObservedCapabilities, caps)
		if newerObservation(at, status.CapabilityObservedAt) {
			status.CapabilityObservedAt = &at
		}
	}
	if reflect.DeepEqual(status, before) {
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
