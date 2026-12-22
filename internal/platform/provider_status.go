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
	var specs []domain.DriverSpec
	if catalog, ok := s.provider.(domain.DriverCatalog); ok {
		specs = catalog.Specs()
	}
	if len(statuses) == 0 && len(specs) == 0 {
		return statuses, nil
	}
	return view(ctx, s, func(r domain.Reader) ([]domain.ProviderStatus, error) {
		for i, status := range statuses {
			var err error
			if status.Install == domain.InstallPresent && status.Selection().Bound() {
				err = mergeProviderSnapshots(r, &statuses[i])
			} else {
				statuses[i], err = r.ProviderObservation(status.ID)
			}
			if err != nil {
				return nil, err
			}
			statuses[i].DriverSpec = status.DriverSpec.Clone()
			statuses[i].MCPToolRoute = s.supportsMCPTools(status)
			if observer, ok := s.provider.(connectionObserver); ok && status.Capabilities.ConnectionConfig {
				statuses[i].Connection.Route = observer.ConnectionObservation(statuses[i])
			}
		}
		for _, spec := range specs {
			if slices.ContainsFunc(statuses, func(status domain.ProviderStatus) bool { return status.ID == spec.ID }) {
				continue
			}
			status := domain.ProviderStatus{
				DriverSpec: spec, Install: domain.InstallUnchecked, Account: domain.AccountUnknown,
				Connectivity: domain.ConnectivityUnchecked, Trust: domain.TrustedLocal,
			}
			if spec.Capabilities.ConnectionConfig {
				model, err := selectedConnectionModel(r, spec.ID)
				if err != nil {
					return nil, err
				}
				status.Connection.SelectedModel = model
			}
			statuses = append(statuses, status)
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

type providerProber interface {
	ProbeProvider(context.Context, string) (domain.ProviderStatus, error)
}

type providerInstaller interface {
	providerProber
	ProviderInstallations(context.Context) ([]domain.ProviderInstallations, error)
	BindProviderChoice(context.Context, string, domain.ProviderBinary) (domain.ProviderChoice, error)
	UseProviderChoices(map[string]domain.ProviderChoice)
}

type connectionObserver interface {
	ConnectionObservation(domain.ProviderStatus) *domain.RouteObservation
}

type connectionSelector interface {
	domain.DriverCatalog
	providerProber
	ConfigureConnection(string, domain.ConnectionModel)
}

func selectedConnectionModel(r domain.Reader, id string) (domain.ConnectionModel, error) {
	prior, err := r.ProviderObservation(id)
	if errors.Is(err, domain.NotFound) {
		return domain.ConnectionModel{}, nil
	}
	return prior.Connection.SelectedModel, err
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
	if catalog, ok := s.provider.(domain.DriverCatalog); ok {
		unchecked.DriverSpec, _ = catalog.Spec(id)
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
		if unchecked.Capabilities.ConnectionConfig {
			model, err := selectedConnectionModel(tx, id)
			if err != nil {
				return domain.ProviderBinary{}, err
			}
			unchecked.Connection.SelectedModel = model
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

func (s *Service) ConfigureProviderConnection(ctx context.Context, id string, choice domain.ConnectionModel, m domain.Mutation) (domain.ConnectionModel, error) {
	adapter, ok := s.provider.(connectionSelector)
	if !ok {
		return domain.ConnectionModel{}, domain.Unavailable
	}
	spec, found := adapter.Spec(id)
	if !found {
		return domain.ConnectionModel{}, domain.NotFound
	}
	if !spec.Capabilities.ConnectionConfig {
		return domain.ConnectionModel{}, domain.Problem{Code: domain.Invalid, Message: "所选服务商不支持连接配置"}
	}
	s.reprobeMu.Lock()
	defer s.reprobeMu.Unlock()
	prior := s.providerStatus(id)
	unchecked := domain.ProviderStatus{
		DriverSpec: spec, Path: prior.Path, Version: prior.Version, Install: prior.Install,
		Connection: domain.ProviderConnection{SelectedModel: choice},
		Account:    domain.AccountUnknown, Connectivity: domain.ConnectivityUnchecked, Trust: domain.TrustedLocal,
		Evidence: "模型选择已保存，尚未完成检测",
	}
	if unchecked.Install == "" {
		unchecked.Install = domain.InstallUnchecked
	}
	changed := false
	out, err := mutate(ctx, s, "configure_provider_connection", domain.LocalUser, domain.ID(id), m, func(tx domain.Transaction, events *[]domain.Event) (domain.ConnectionModel, error) {
		if choice != (domain.ConnectionModel{}) && !choice.Valid() {
			return domain.ConnectionModel{}, domain.Problem{Code: domain.Invalid, Message: "请同时填写有效的厂商和模型 ID"}
		}
		if err := tx.SaveProviderObservation(unchecked); err != nil {
			return domain.ConnectionModel{}, err
		}
		s.probeMu.Lock()
		changed = true
		emit(events, domain.EventProvider, domain.Scope{}, domain.ID(id))
		return choice, nil
	})
	if changed {
		if err == nil {
			s.setProviderStatusLocked(unchecked)
		}
		s.probeMu.Unlock()
	}
	if err != nil {
		return out, err
	}
	if changed || prior.ID == id && prior.CheckedAt.IsZero() && prior.Connection.SelectedModel == out {
		s.probeProviderSelection(ctx, id)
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

func (s *Service) configureConnections(ctx context.Context, id string) (map[string]domain.ConnectionModel, error) {
	adapter, ok := s.provider.(connectionSelector)
	if !ok {
		return nil, nil
	}
	specs := adapter.Specs()
	models, err := view(ctx, s, func(r domain.Reader) (map[string]domain.ConnectionModel, error) {
		models := make(map[string]domain.ConnectionModel)
		for _, spec := range specs {
			if !spec.Capabilities.ConnectionConfig || id != "" && spec.ID != id {
				continue
			}
			model, err := selectedConnectionModel(r, spec.ID)
			if err != nil {
				return nil, err
			}
			models[spec.ID] = model
		}
		return models, nil
	})
	if err != nil {
		return nil, err
	}
	for provider, model := range models {
		adapter.ConfigureConnection(provider, model)
	}
	return models, nil
}

func (s *Service) reprobeProviders(ctx context.Context, id string) ([]domain.ProviderStatus, error) {
	if adapter, ok := s.provider.(providerInstaller); ok && id == "" {
		choices, err := view(ctx, s, func(r domain.Reader) (map[string]domain.ProviderChoice, error) {
			return r.ProviderChoices()
		})
		if err != nil {
			return nil, err
		}
		adapter.UseProviderChoices(choices)
	}
	models, err := s.configureConnections(ctx, id)
	if err != nil {
		return nil, err
	}
	var statuses []domain.ProviderStatus
	if id == "" {
		statuses, err = s.provider.Probe(ctx)
	} else if adapter, ok := s.provider.(providerProber); ok {
		var status domain.ProviderStatus
		status, err = adapter.ProbeProvider(ctx, id)
		statuses = []domain.ProviderStatus{status}
	} else {
		return nil, domain.Unavailable
	}
	if err != nil {
		return nil, err
	}
	if err := s.db.Update(ctx, func(tx domain.Transaction) error {
		for i := range statuses {
			status := &statuses[i]
			if choice, configured := models[status.ID]; configured {
				status.Connection.SelectedModel = choice
			}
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
			snapshot := *status
			if err := mergeProviderSnapshots(tx, &snapshot); err != nil {
				return err
			}
			if err := tx.SaveProviderSnapshot(snapshot); err != nil {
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

func mergeProviderSnapshots(r domain.Reader, status *domain.ProviderStatus) error {
	key := status.Selection()
	for _, identity := range []string{status.ExecutableIdentity, status.DiscoveredExecutableIdentity} {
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
		connection := &status.Connection
		if last := prior.Connection.LastRun; status.Capabilities.ConnectionConfig && last != nil &&
			(connection.LastRun == nil || last.ObservedAt.After(connection.LastRun.ObservedAt)) {
			connection.LastRun = last
		}
		if status.Capabilities.Direct != prior.Capabilities.Direct || status.Capabilities.OrdinaryKernel != prior.Capabilities.OrdinaryKernel {
			continue
		}
		sameConnection := status.Capabilities.ConnectionConfig == prior.Capabilities.ConnectionConfig &&
			(!status.Capabilities.ConnectionConfig || connection.ResolvedModel.Valid() && connection.ConnectionEvidence == prior.Connection.ConnectionEvidence)
		if sameConnection && prior.ConnectivityEvidence != nil && connection.SelectedModel == prior.Connection.SelectedModel &&
			(status.ConnectivityEvidence == nil || prior.ConnectivityEvidence.ObservedAt.After(status.ConnectivityEvidence.ObservedAt)) {
			status.Connectivity, status.ConnectivityEvidence = prior.Connectivity, prior.ConnectivityEvidence
		}
		if prior.TrustObservedAt != nil && newerObservation(*prior.TrustObservedAt, status.TrustObservedAt) {
			status.Trust, status.TrustObservedAt = prior.Trust, prior.TrustObservedAt
		}
		status.ObservedCapabilities = mergeCapabilities(status.ObservedCapabilities, prior.ObservedCapabilities)
		if sameConnection && (status.ExecutableIdentity == "" || status.ExecutableIdentity == identity) &&
			(status.Capabilities.ConnectionConfig || prior.CapabilityObservedAt != nil && newerObservation(*prior.CapabilityObservedAt, status.CapabilityObservedAt)) {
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
	current := true
	if status.Capabilities.ConnectionConfig {
		model := evidence.Connection.ResolvedModel
		account := evidence.Connection.AccountProvider
		verified := model.Valid() && (account == model.Provider || account == "" && status.Account == domain.AccountNotRequired)
		if verified && evidence.Outcome == domain.ModelResponse &&
			(status.Connection.LastRun == nil || at.After(status.Connection.LastRun.ObservedAt)) {
			status.Connection.LastRun = &evidence
		}
		current = verified && status.Connection.ConnectionEvidence == evidence.Connection
	}
	var connectivity domain.ConnectivityState
	switch {
	case evidence.Outcome == domain.ModelResponse:
		connectivity = domain.ConnectivityAvailable
	case evidence.Outcome == domain.ModelNetworkFailure:
		connectivity = domain.ConnectivityUnavailable
	case evidence.Outcome == domain.ModelRateLimited || evidence.Outcome.Exhausted():
		connectivity = domain.ConnectivityLimited
	}
	if connectivity != "" && current &&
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
	cacheObserved := current && evidence.PromptCacheKeyApplied != nil && newerObservation(at, status.CapabilityObservedAt)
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
