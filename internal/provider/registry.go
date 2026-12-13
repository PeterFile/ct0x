package provider

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"agentworkspace/internal/domain"
)

type AdapterTransport string

const (
	TransportACP            AdapterTransport = "acp"
	TransportNonInteractive AdapterTransport = "non-interactive"
	TransportPTY            AdapterTransport = domain.TerminalTransport
)

type AdapterDescriptor struct {
	ID           string
	Path         string
	Version      string
	NoAccount    bool
	Args         []string
	Env          []string
	Transport    AdapterTransport
	Capabilities domain.AdapterCapabilities
	Timeout      time.Duration
}

func (d AdapterDescriptor) hasMCPToolRoute() bool {
	return d.Transport == TransportACP && d.Capabilities.MCP
}

type registeredAdapter struct {
	AdapterDescriptor
	file               executableFile
	executableIdentity string
	production         *productionAdapter
}

func (d registeredAdapter) selection() domain.ProviderSelection {
	return domain.ProviderSelection{ID: d.ID, Path: d.Path, Version: d.Version, Transport: string(d.Transport),
		ExecutableIdentity: d.executableIdentity}
}

func (d registeredAdapter) install() domain.InstallState {
	file, err := executableStat(d.Path)
	if errors.Is(err, os.ErrNotExist) {
		return domain.InstallMissing
	}
	if err != nil || file != d.file || (d.production != nil && (!d.production.verified || !d.production.available() ||
		(d.Transport == TransportPTY && !terminalSandboxAvailable()))) {
		return domain.InstallIncompatible
	}
	return domain.InstallPresent
}

func (d registeredAdapter) status() domain.ProviderStatus {
	sel := d.selection()
	name := sel.ID
	if d.production != nil && d.production.displayName != "" {
		name = d.production.displayName
	}
	s := domain.ProviderStatus{ID: sel.ID, Name: name, Path: sel.Path, Transport: sel.Transport,
		Install: d.install(), Account: domain.AccountUnknown, Connectivity: domain.ConnectivityUnchecked,
		Trust: domain.TrustedLocal, CheckedAt: time.Now().UTC()}
	if s.Install != domain.InstallPresent {
		return s
	}
	s.MCPToolRoute = d.hasMCPToolRoute()
	s.PTYAgent = d.production != nil && d.production.ptyAgent
	s.Version, s.ExecutableIdentity = sel.Version, sel.ExecutableIdentity
	switch {
	case d.production != nil && d.production.openCode != nil:
		s.Evidence = "启动时登记的本地模型 OpenCode ACP，已核验程序摘要"
	case d.production != nil && !d.production.pinnedHash:
		s.Evidence = "启动时登记并完成运行时实证绑定的适配器"
	case d.production != nil && d.production.policyEnabled():
		s.Evidence = "启动时登记并启用策略能力的适配器"
	case d.production != nil:
		s.Evidence = "启动时登记并绑定摘要的离线适配器"
	case s.Version != "":
		s.Evidence = "控制器登记的离线版本"
	}
	if d.NoAccount {
		s.Account = domain.AccountNotRequired
	}
	return s
}

type Registry struct {
	base            domain.Provider
	selection       selectionController
	selected        map[string]registeredAdapter
	productionRoot  string
	mu              sync.Mutex
	active          map[domain.ProcessIdentity]*adapterExecution
	protectedRoutes *protectedRoutePool
	closed          bool
}

type selectionController interface {
	ProviderInstallations(context.Context) ([]domain.ProviderInstallations, error)
	BindProviderChoice(context.Context, string, domain.ProviderBinary) (domain.ProviderChoice, error)
	UseProviderChoices(map[string]domain.ProviderChoice)
	ProbeProvider(context.Context, string) (domain.ProviderStatus, error)
}

type adapterExecution struct {
	claim  [32]byte
	cancel chan struct{}
}

type adapterResult struct {
	state                 domain.RunState
	exitCode              int
	accepted              bool
	text                  string
	reason                string
	usage                 *domain.Usage
	contextWindow         *domain.ContextWindowObservation
	promptCacheKeyApplied *bool
}

var _ domain.GatedLaunchProvider = (*Registry)(nil)
var _ domain.WorktreeVolumeExecutionProvider = (*Registry)(nil)
var _ domain.NativeExecutionProvider = (*Registry)(nil)

var errAdapterCancelRequested = errors.New("已请求取消提供方执行")

func NewRegistry(base domain.Provider, selected ...AdapterDescriptor) (*Registry, error) {
	return newRegistry(base, false, selected...)
}

func newRegistry(base domain.Provider, terminal bool, selected ...AdapterDescriptor) (*Registry, error) {
	if base == nil {
		return nil, domain.Invalid
	}
	selection, _ := base.(selectionController)
	var reservedIDs []string
	if reservations, ok := base.(interface{ ReservedProviderIDs() []string }); ok {
		reservedIDs = reservations.ReservedProviderIDs()
	}
	r := &Registry{base: base, selection: selection, selected: make(map[string]registeredAdapter, len(selected)), active: make(map[domain.ProcessIdentity]*adapterExecution)}
	for _, d := range selected {
		if !nativeID.MatchString(d.ID) || !filepath.IsAbs(d.Path) || d.Timeout <= 0 {
			return nil, domain.Invalid
		}
		_, exists := r.selected[d.ID]
		if exists || slices.Contains(reservedIDs, d.ID) || slices.ContainsFunc(nativeCLIs, func(cli nativeCLI) bool { return cli.id == d.ID }) {
			return nil, domain.Conflict
		}
		if d.Transport != TransportACP && d.Transport != TransportNonInteractive && (d.Transport != TransportPTY || !terminal) {
			return nil, domain.Invalid
		}
		allowed := domain.AdapterCapabilities{MCP: d.hasMCPToolRoute()}
		if d.Capabilities != allowed {
			return nil, domain.Invalid
		}
		d.Args, d.Env = slices.Clone(d.Args), slices.Clone(d.Env)
		adapter := registeredAdapter{AdapterDescriptor: d}
		if file, err := executableStat(d.Path); err == nil && file.mode&unix.S_IFMT == unix.S_IFREG && file.mode&0111 != 0 {
			adapter.file = file
			adapter.executableIdentity = file.fingerprint()
		}
		r.selected[d.ID] = adapter
	}
	return r, nil
}

func (r *Registry) Probe(ctx context.Context) ([]domain.ProviderStatus, error) {
	statuses, err := r.base.Probe(ctx)
	if err != nil || len(r.selected) == 0 {
		return statuses, err
	}
	out := make([]domain.ProviderStatus, 0, len(statuses)+len(r.selected))
	for _, status := range statuses {
		if _, registered := r.selected[status.ID]; !registered {
			out = append(out, status)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(r.selected)) {
		out = append(out, r.selected[id].status())
	}
	return out, ctx.Err()
}

func (r *Registry) ProviderInstallations(ctx context.Context) ([]domain.ProviderInstallations, error) {
	if r.selection == nil {
		return []domain.ProviderInstallations{}, nil
	}
	return r.selection.ProviderInstallations(ctx)
}

func (r *Registry) BindProviderChoice(ctx context.Context, id string, choice domain.ProviderBinary) (domain.ProviderChoice, error) {
	if _, ok := r.selected[id]; ok {
		return domain.ProviderChoice{}, domain.Invalid
	}
	if r.selection == nil {
		return domain.ProviderChoice{}, domain.Unavailable
	}
	return r.selection.BindProviderChoice(ctx, id, choice)
}

func (r *Registry) UseProviderChoices(choices map[string]domain.ProviderChoice) {
	if r.selection != nil {
		r.selection.UseProviderChoices(choices)
	}
}

func (r *Registry) UsePiModel(model domain.PiModel) {
	if base, ok := r.selection.(interface{ UsePiModel(domain.PiModel) }); ok {
		base.UsePiModel(model)
	}
}

func (r *Registry) ProbeProvider(ctx context.Context, id string) (domain.ProviderStatus, error) {
	if d, ok := r.selected[id]; ok {
		return d.status(), ctx.Err()
	}
	if r.selection == nil {
		return domain.ProviderStatus{}, domain.Unavailable
	}
	return r.selection.ProbeProvider(ctx, id)
}

func (r *Registry) PrepareNativeCapability(ctx context.Context, selection domain.ProviderSelection) (*domain.NativeExecutionReadiness, error) {
	if _, registered := r.selected[selection.ID]; registered {
		return nil, nil
	}
	if base, ok := r.base.(domain.NativeCapabilityPreparer); ok {
		return base.PrepareNativeCapability(ctx, selection)
	}
	return nil, nil
}

func (r *Registry) AlternateModelCandidate(selection domain.ProviderSelection) func(string) bool {
	if _, registered := r.selected[selection.ID]; registered {
		return nil
	}
	if base, ok := r.base.(domain.ModelAccountProvider); ok {
		return base.AlternateModelCandidate(selection)
	}
	return nil
}

func (r *Registry) CheckModelAccount(ctx context.Context, selection domain.ProviderSelection, model string) error {
	if d, ok := r.selected[selection.ID]; ok && d.production != nil && d.production.openCode != nil {
		if selection != d.selection() || d.install() != domain.InstallPresent || !d.production.openCode.allows(model) {
			return domain.Unavailable
		}
		return nil
	}
	if base, ok := r.base.(domain.ModelAccountChecker); ok {
		return base.CheckModelAccount(ctx, selection, model)
	}
	return domain.Unavailable
}

func (r *Registry) Compact(ctx context.Context, req domain.RunRequest) (domain.CompactionReceipt, error) {
	if _, ok := r.selected[req.ProviderID]; ok {
		return domain.CompactionReceipt{State: domain.CompactionFailed, NativeSessionID: req.NativeSessionID, Reason: "所选传输不支持会话压缩"}, domain.Unavailable
	}
	req.OrdinaryKernel = r.OrdinaryKernelRun(req.ProviderID) && req.NativeScope == nil
	return r.base.Compact(ctx, req)
}

func (r *Registry) LaunchBootID() (string, error) {
	return bootIdentity()
}

func (r *Registry) GatesLaunch(id string) bool {
	if _, registered := r.selected[id]; registered {
		return true
	}
	base, ok := r.base.(domain.GatedLaunchProvider)
	return ok && base.GatesLaunch(id)
}

func (r *Registry) SupportsNativeExecution(id string) bool {
	if _, registered := r.selected[id]; registered {
		return false
	}
	base, ok := r.base.(domain.NativeExecutionProvider)
	return ok && base.SupportsNativeExecution(id)
}

func (r *Registry) SupportsWorktreeVolumeExecution(id string) bool {
	if _, registered := r.selected[id]; registered {
		return false
	}
	base, ok := r.base.(domain.WorktreeVolumeExecutionProvider)
	return ok && base.SupportsWorktreeVolumeExecution(id)
}

func (r *Registry) SupportsNativeVerification(id string) bool {
	if _, registered := r.selected[id]; registered {
		return false
	}
	base, ok := r.base.(domain.NativeVerificationProvider)
	return ok && base.SupportsNativeVerification(id)
}

func (r *Registry) SupportsDarwinVerification(id string) bool {
	if _, registered := r.selected[id]; registered {
		return false
	}
	base, ok := r.base.(domain.DarwinVerificationProvider)
	return ok && base.SupportsDarwinVerification(id)
}

func (r *Registry) InspectDarwinVerification(ctx context.Context, lease domain.DarwinVerificationLease) (domain.ProcessState, error) {
	if base, ok := r.base.(domain.DarwinVerificationProvider); ok {
		return base.InspectDarwinVerification(ctx, lease)
	}
	return "", domain.Unavailable
}

func (r *Registry) CleanupDarwinVerification(ctx context.Context, lease domain.DarwinVerificationLease) error {
	if base, ok := r.base.(domain.DarwinVerificationProvider); ok {
		return base.CleanupDarwinVerification(ctx, lease)
	}
	return domain.Unavailable
}

func (r *Registry) InspectNativeWorker(ctx context.Context, identity domain.NativeWorkerIdentity) (domain.ProcessState, error) {
	if base, ok := r.base.(domain.NativeExecutionProvider); ok {
		return base.InspectNativeWorker(ctx, identity)
	}
	return "", domain.Unavailable
}

func (r *Registry) Inspect(ctx context.Context, id domain.ProcessIdentity) (domain.ProcessState, error) {
	state, err := r.base.Inspect(ctx, id)
	if err == nil && state == domain.ProcessAbsent {
		state, err = r.inspectSandboxProcess(ctx, id, "opencode")
		if err == nil && state == domain.ProcessAbsent {
			state, err = r.inspectSandboxProcess(ctx, id, "pty")
		}
		if err == nil && state == domain.ProcessAbsent {
			r.forget(id)
		}
	}
	return state, err
}

func (r *Registry) Cancel(ctx context.Context, id domain.ProcessIdentity, claimToken string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	run := r.active[id]
	if run == nil {
		r.mu.Unlock()
		return r.base.Cancel(ctx, id, claimToken)
	}
	defer r.mu.Unlock()
	if run.claim != sha256.Sum256([]byte(claimToken)) {
		return domain.PreconditionFailed
	}
	if !cancelRequested(run.cancel) {
		close(run.cancel)
	}
	return nil
}

func (r *Registry) Close() error {
	r.mu.Lock()
	r.closed = true
	for _, run := range r.active {
		if !cancelRequested(run.cancel) {
			close(run.cancel)
		}
	}
	routes := r.protectedRoutes
	r.mu.Unlock()
	var routeErr error
	if routes != nil {
		routeErr = routes.close()
	}
	if base, ok := r.base.(interface{ Close() error }); ok {
		return errors.Join(routeErr, base.Close())
	}
	return routeErr
}

func (r *Registry) forget(id domain.ProcessIdentity) {
	r.mu.Lock()
	delete(r.active, id)
	r.mu.Unlock()
}

func cancelRequested(cancel <-chan struct{}) bool {
	select {
	case <-cancel:
		return true
	default:
		return false
	}
}

func (r *Registry) OrdinaryKernelRun(id string) bool {
	if r.productionRoot == "" || (runtime.GOOS != "linux" && runtime.GOOS != "darwin") {
		return false
	}
	if _, builtin := r.base.(*Provider); !builtin {
		return false
	}
	if d, registered := r.selected[id]; registered {
		return d.production != nil && (d.Transport != TransportPTY || d.production.ptyAgent)
	}
	_, managed := managedCLIByID(id)
	return managed
}

func (r *Registry) Run(ctx context.Context, req domain.RunRequest, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	d, ok := r.selected[req.ProviderID]
	if !ok {
		req.OrdinaryKernel = r.OrdinaryKernelRun(req.ProviderID) && req.NativeScope == nil
		return r.base.Run(ctx, req, event)
	}
	receipt := domain.ExecutionReceipt{State: domain.RunNotStarted}
	if d.Transport == TransportPTY && (d.production == nil || !d.production.ptyAgent) {
		return receipt, domain.Problem{Code: domain.Unavailable, Message: "终端适配器只接受本地用户的人工终端操作"}
	}
	if req.SessionID == "" || req.ClaimToken == "" || req.Prompt == "" || event == nil || !filepath.IsAbs(req.CWD) ||
		req.NativeSessionID != "" || req.NativeScope != nil || req.WorktreeVolume != nil || req.DarwinVerification != nil ||
		(req.Trust != "" && req.Trust != domain.TrustedLocal) ||
		(req.NetworkMode != "" && !req.NetworkMode.Valid()) {
		return receipt, domain.Invalid
	}
	var mcp *acpMCPServer
	if req.MCPURL != "" || req.MCPToken != "" {
		binding, err := acpLoopbackMCP(req)
		if err != nil {
			return receipt, err
		}
		if d.hasMCPToolRoute() {
			mcp = binding
		}
	}
	if d.Transport == TransportPTY {
		return r.runPTYAgent(ctx, d, req, event)
	}
	var openCodeModel string
	if d.production != nil && d.production.openCode != nil {
		modelID := d.production.openCode.id
		openCodeModel = openCodeModelPrefix + modelID
		if req.ThinkingLevel != "" || !d.production.openCode.allows(req.Model) {
			return receipt, domain.Problem{Code: domain.Invalid, Message: "OpenCode ACP 仅使用登记的本地模型"}
		}
		if !d.production.available() {
			return receipt, domain.Problem{Code: domain.Unavailable, Message: "本地 OpenCode 需要 Linux amd64、bubblewrap 与 Landlock"}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, d.Timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return receipt, err
	}
	checkExecutable := func() error {
		if d.install() != domain.InstallPresent {
			receipt.Reason = "已登记的适配器可执行文件缺失、不可执行或已变化，请重新登记"
			return domain.Problem{Code: domain.Unavailable, Message: receipt.Reason}
		}
		return nil
	}
	if err := checkExecutable(); err != nil {
		return receipt, err
	}
	selection := d.selection()
	var cmd *exec.Cmd
	var cleanup func()
	var launch *openCodeLaunch
	var fence *sandboxFence
	var err error
	if openCodeModel != "" {
		launch, err = prepareOpenCodeLaunch(ctx, d, req.OpenQuestion != nil)
		if err != nil {
			return receipt, err
		}
		defer launch.close()
		cmd, req.CWD = launch.command, launch.work
		cleanup = func() { launch.remove() }
	} else {
		cmd, req, cleanup, err = d.command(ctx, req)
		if err != nil {
			return receipt, err
		}
		if mcp != nil {
			mcp, err = acpLoopbackMCP(req)
			if err != nil {
				cleanup()
				return receipt, err
			}
		}
		fence, err = attachPolicySandboxFence(cmd)
		if err != nil {
			cleanup()
			return receipt, err
		}
		if fence != nil {
			defer fence.close()
		}
	}
	released := false
	defer func() {
		if !released {
			cleanup()
		}
	}()
	run := &adapterExecution{claim: sha256.Sum256([]byte(req.ClaimToken)), cancel: make(chan struct{})}
	w, err := startWire(ctx, cmd, func(e domain.ProviderEvent) error {
		id := *e.Process
		if launch != nil {
			if err := launch.stage(id); err != nil {
				return err
			}
		}
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			return domain.Unavailable
		}
		receipt.Process, r.active[id] = id, run
		r.mu.Unlock()
		if err := event(domain.ProviderEvent{Process: &id, Selection: selection}); err != nil {
			return err
		}
		if cancelRequested(run.cancel) {
			return errAdapterCancelRequested
		}
		return checkExecutable()
	})
	if err != nil {
		r.forget(receipt.Process)
		if errors.Is(err, errAdapterCancelRequested) {
			now := time.Now().UTC()
			receipt.State, receipt.FinishedAt = domain.RunAborted, &now
			return receipt, nil
		}
		if receipt.Process.PID == 0 {
			return receipt, domain.Problem{Code: domain.Unavailable, Message: "无法启动提供方或确认其进程身份"}
		}
		return receipt, err
	}
	released = true
	if launch != nil {
		err := launch.arm(ctx, receipt.Process)
		if err == nil {
			r.mu.Lock()
			switch {
			case cancelRequested(run.cancel):
				err = errAdapterCancelRequested
			case r.closed:
				err = domain.Unavailable
			default:
				err = ctx.Err()
				if err == nil {
					err = launch.fence.Permit()
				}
			}
			r.mu.Unlock()
		}
		if err != nil {
			drained := launch.drained()
			_ = launch.fence.Close()
			_, absent, _ := w.finish(nil)
			if drained && absent {
				r.forget(receipt.Process)
				cleanup()
				if errors.Is(err, errAdapterCancelRequested) {
					now := time.Now().UTC()
					receipt.State, receipt.FinishedAt = domain.RunAborted, &now
					return receipt, nil
				}
			}
			receipt.State, receipt.Reason = domain.RunUnknown, "OpenCode 沙箱启动身份需要对账"
			return receipt, err
		}
	} else if fence != nil {
		err := fence.armAndPermit(ctx, func() error {
			r.mu.Lock()
			defer r.mu.Unlock()
			switch {
			case cancelRequested(run.cancel):
				return errAdapterCancelRequested
			case r.closed:
				return domain.Unavailable
			default:
				return ctx.Err()
			}
		})
		if err != nil {
			drained := fence.drained()
			fence.close()
			_, absent, _ := w.finish(nil)
			if drained && absent {
				r.forget(receipt.Process)
				cleanup()
				if errors.Is(err, errAdapterCancelRequested) {
					now := time.Now().UTC()
					receipt.State, receipt.FinishedAt = domain.RunAborted, &now
					return receipt, nil
				}
			}
			receipt.State, receipt.Reason = domain.RunUnknown, "适配器沙箱启动身份需要对账"
			return receipt, err
		}
	}

	activity := activitySink{token: req.MCPToken, cwd: req.CWD, event: func(e domain.ProviderEvent) error {
		e.Selection = selection
		return event(e)
	}}
	var result adapterResult
	var acp acpConnection
	var onFrame func(json.RawMessage) error
	hasClaim := func(value string) bool { return req.ClaimToken != "" && strings.Contains(value, req.ClaimToken) }
	accept := func() error {
		if nativeID.MatchString(acp.session) && !hasClaim(acp.session) {
			receipt.NativeSessionID = acp.session
		}
		return acknowledge(&receipt, event)
	}
	if d.Transport == TransportACP {
		acp = acpConnection{
			w: w, cancel: run.cancel, accept: accept, openCodeModel: openCodeModel, expectedVersion: d.Version,
			activity: &activity,
		}
		result, err = acp.run(req, mcp)
		if result.accepted {
			onFrame = acp.trailingFrame
		}
	} else {
		result, err = runNonInteractive(w, req, run.cancel, &activity)
	}
	exitCode, absent, frameErr := w.finish(onFrame)
	if launch != nil {
		drained := launch.drained()
		absent = absent && drained
	} else if fence != nil {
		drained := fence.drained()
		absent = absent && drained
	}
	if absent {
		r.forget(receipt.Process)
		cleanup()
	}
	receipt.State, receipt.Reason = domain.RunUnknown, "提供方未返回可核验的终态，需对账"
	if ctx.Err() != nil {
		return receipt, ctx.Err()
	}
	if absent && activity.err != nil {
		return receipt, activity.err
	}
	if !absent || result.state == "" || exitCode != result.exitCode {
		return receipt, protocolError
	}
	if frameErr != nil {
		return receipt, frameErr
	}
	if launch != nil && result.state == domain.RunSucceeded && !launch.delivered.Load() {
		return receipt, domain.Problem{Code: domain.Unavailable, Message: "OpenCode 未取得登记本地模型的完整流式回执"}
	}
	if result.accepted && receipt.AcceptedAt == nil {
		if err := accept(); err != nil {
			return receipt, err
		}
	}
	receipt.State, receipt.Text, receipt.Reason = result.state, result.text, result.reason
	receipt.Usage = result.usage
	if onFrame != nil {
		receipt.Text = acp.text.String()
		acp.recordPromptUsage(&receipt)
		if window := acp.contextWindow; result.state == domain.RunSucceeded && window != nil &&
			window.NativeSessionID == receipt.NativeSessionID && !hasClaim(window.Model) {
			receipt.ContextWindow = window
		}
	} else if window := result.contextWindow; result.state == domain.RunSucceeded && window != nil && !hasClaim(window.Model) {
		receipt.ContextWindow = window
	}
	if receipt.State != domain.RunNotStarted {
		now := time.Now().UTC()
		receipt.FinishedAt = &now
		if err == nil && receipt.State == domain.RunSucceeded && selection.Bound() && d.install() == domain.InstallPresent {
			trust := domain.TrustedLocal
			if d.production != nil {
				trust = domain.ProviderSandbox
			}
			receipt.Provider = &domain.ProviderRunEvidence{
				Selection:             selection,
				Trust:                 trust,
				ObservedAt:            now,
				PromptCacheKeyApplied: result.promptCacheKeyApplied,
			}
			if strings.TrimSpace(receipt.Text) != "" {
				receipt.Provider.Outcome = domain.ModelResponse
			}
		}
	}
	if mcp != nil {
		receipt.Text = strings.ReplaceAll(receipt.Text, req.MCPToken, "[已脱敏]")
	}
	return receipt, err
}
