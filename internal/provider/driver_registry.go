package provider

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/proc"
)

type DriverRegistry struct {
	mu             sync.RWMutex
	drivers        map[string]*registeredDriver
	order          []*registeredDriver
	closed         bool
	closeOnce      sync.Once
	closeErr       error
	productionRoot string
}

var (
	_ domain.DriverCatalog         = (*DriverRegistry)(nil)
	_ domain.GatedLaunchProvider   = (*DriverRegistry)(nil)
	_ domain.NativeWorkerInspector = (*DriverRegistry)(nil)
	_ domain.TerminalDriver        = (*DriverRegistry)(nil)
)

func NewDriverRegistry() *DriverRegistry { return &DriverRegistry{} }

func NewProductionRegistry(paths map[string]string, runtimeDir, config string) (*DriverRegistry, error) {
	if !filepath.IsAbs(runtimeDir) || strings.ContainsRune(runtimeDir, 0) {
		return nil, domain.Invalid
	}
	for id, path := range paths {
		if !ValidID(id) || !filepath.IsAbs(path) || strings.ContainsRune(path, 0) {
			return nil, domain.Invalid
		}
	}
	r := NewDriverRegistry()
	r.productionRoot = filepath.Join(runtimeDir, "offline")
	for _, d := range builtinDrivers(paths, runtimeDir) {
		if err := r.Register(d); err != nil {
			_ = r.Close()
			return nil, err
		}
	}
	if err := r.registerAdapters(paths, r.productionRoot, config); err != nil {
		_ = r.Close()
		return nil, err
	}
	for id := range paths {
		if _, ok := r.lookup(id); !ok {
			_ = r.Close()
			return nil, domain.Problem{Code: domain.Invalid, Message: "--provider-path 指定了未注册的服务商 " + id}
		}
	}
	return r, nil
}

func (r *DriverRegistry) Register(driver AgentDriver) error {
	entry, err := bindDriver(driver)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return domain.Unavailable
	}
	if r.drivers[entry.spec.ID] != nil {
		return domain.Conflict
	}
	if r.drivers == nil {
		r.drivers = make(map[string]*registeredDriver)
	}
	r.drivers[entry.spec.ID] = entry
	r.order = append(r.order, entry)
	return nil
}

func (r *DriverRegistry) lookup(id string) (*registeredDriver, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	d, ok := r.drivers[id]
	return d, ok
}

func (r *DriverRegistry) entries() ([]*registeredDriver, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.closed {
		return nil, domain.Unavailable
	}
	return slices.Clone(r.order), nil
}

func (r *DriverRegistry) active(id string) (*registeredDriver, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.closed {
		return nil, domain.Unavailable
	}
	if d := r.drivers[id]; d != nil {
		return d, nil
	}
	return nil, domain.Invalid
}

func (r *DriverRegistry) Spec(id string) (DriverSpec, bool) {
	d, ok := r.lookup(id)
	if !ok {
		return DriverSpec{}, false
	}
	return d.spec.Clone(), true
}

func (r *DriverRegistry) Specs() []DriverSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	specs := make([]DriverSpec, len(r.order))
	for i, d := range r.order {
		specs[i] = d.spec.Clone()
	}
	return specs
}

type batchProber interface {
	probeBatch(context.Context) (domain.ProviderStatus, error)
}

func (d *registeredDriver) probe(ctx context.Context, batch bool) (domain.ProviderStatus, error) {
	probe := d.driver.Probe
	if p, ok := d.driver.(batchProber); ok && batch {
		probe = p.probeBatch
	}
	status, err := probe(ctx)
	if err != nil {
		return domain.ProviderStatus{}, err
	}
	status.DriverSpec = d.spec.Clone()
	status.MCPToolRoute = status.MCPToolRoute && d.spec.Capabilities.MCPToolRoute
	if status.BoundaryEnforcement == "" {
		status.BoundaryEnforcement, status.BoundaryReason = domain.BoundaryUnavailable, "驱动未声明执行边界"
	}
	return status, ctx.Err()
}

func (r *DriverRegistry) Probe(ctx context.Context) ([]domain.ProviderStatus, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	drivers, err := r.entries()
	if err != nil {
		return nil, err
	}
	proc.Forget()
	out := make([]domain.ProviderStatus, len(drivers))
	errs := make([]error, len(drivers))
	var probes sync.WaitGroup
	for i, d := range drivers {
		probes.Go(func() { out[i], errs[i] = d.probe(ctx, true) })
	}
	probes.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return out, ctx.Err()
}

func (r *DriverRegistry) ProbeProvider(ctx context.Context, id string) (domain.ProviderStatus, error) {
	d, err := r.active(id)
	if err != nil {
		return domain.ProviderStatus{}, err
	}
	return d.probe(ctx, false)
}

func (r *DriverRegistry) Close() error {
	r.closeOnce.Do(func() {
		r.mu.Lock()
		r.closed = true
		drivers := r.order
		r.mu.Unlock()
		for _, d := range drivers {
			r.closeErr = errors.Join(r.closeErr, d.driver.Close())
		}
	})
	return r.closeErr
}

func (r *DriverRegistry) LaunchBootID() (string, error) { return bootIdentity() }

func (r *DriverRegistry) GatesLaunch(id string) bool {
	d, ok := r.lookup(id)
	return ok && d.spec.Capabilities.GatedLaunch
}

func (r *DriverRegistry) OrdinaryKernelRun(id string) bool {
	d, ok := r.lookup(id)
	return ok && d.spec.Capabilities.OrdinaryKernel
}

func (r *DriverRegistry) InspectNativeWorker(ctx context.Context, identity domain.NativeWorkerIdentity) (domain.ProcessState, error) {
	return inspectNativeWorker(ctx, identity)
}

func (r *DriverRegistry) Inspect(ctx context.Context, id string, process domain.ProcessIdentity) (domain.ProcessState, error) {
	if d, ok := r.lookup(id); ok {
		return d.driver.Inspect(ctx, process)
	}
	state, err := inspectProcess(ctx, process)
	if err != nil || state != domain.ProcessAbsent {
		return state, err
	}
	return inspectSandboxMarkers(ctx, r.productionRoot, process)
}

func (r *DriverRegistry) Cancel(ctx context.Context, id string, process domain.ProcessIdentity, claim string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	d, ok := r.lookup(id)
	if !ok {
		return domain.PreconditionFailed
	}
	return d.driver.Cancel(ctx, process, claim)
}

type parkedSession interface {
	parkedSession(domain.RunRequest, domain.ExecutionReceipt) func()
}

func (r *DriverRegistry) ParkedSession(req domain.RunRequest, receipt domain.ExecutionReceipt) func() {
	d, err := r.active(req.ProviderID)
	if err != nil || !d.spec.Capabilities.Resume || !d.spec.Capabilities.Direct || req.SingleUse || req.OrdinaryKernel || req.MCPURL != "" || req.MCPToken != "" ||
		req.ClaimToken == "" || req.Boundary == nil || receipt.State != domain.RunSucceeded || receipt.BoundaryEnforcement != domain.BoundaryEnforced || receipt.Provider == nil {
		return nil
	}
	p, ok := d.driver.(parkedSession)
	if !ok {
		return nil
	}
	return p.parkedSession(req, receipt)
}
