package provider

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"agentworkspace/internal/domain"

	"golang.org/x/sys/unix"
)

type AdapterTransport string

const (
	TransportACP            AdapterTransport = "acp"
	TransportNonInteractive AdapterTransport = "non-interactive"
	TransportPTY            AdapterTransport = domain.TerminalTransport
)

type AdapterDescriptor struct {
	RuntimeDir           string
	ID                   string
	DisplayName          string
	AccountSpec          *domain.AccountSpec
	NativeSkillDir       string
	ProtectedHomeEnvVars []string
	Models               []domain.ProviderModel
	PTYAgent             bool
	Path                 string
	Version              string
	NoAccount            bool
	Args                 []string
	Env                  []string
	Transport            AdapterTransport
	Capabilities         domain.DriverCapabilities
	ACP                  ACPSpec
	Timeout              time.Duration
}

var compactExtension = regexp.MustCompile(`^_[a-zA-Z0-9][a-zA-Z0-9._-]*(/[a-zA-Z0-9][a-zA-Z0-9._-]*)*$`)

type adapterDriver struct {
	AdapterDescriptor
	file               executableFile
	executableIdentity string
	production         *productionAdapter

	mu     sync.Mutex
	active map[domain.ProcessIdentity]*adapterExecution
	closed bool
}

func (d *adapterDriver) boundSelection() domain.ProviderSelection {
	return domain.ProviderSelection{ID: d.ID, Path: d.Path, Version: d.Version, Transport: string(d.Transport),
		ExecutableIdentity: d.executableIdentity}
}

func (d *adapterDriver) install() domain.InstallState {
	file, err := executableStat(d.Path)
	if errors.Is(err, os.ErrNotExist) {
		return domain.InstallMissing
	}
	if err != nil || file != d.file || (d.production != nil && (!d.production.verified || !d.production.available() ||
		(d.Transport == TransportPTY && !d.direct() && !terminalSandboxAvailable()))) {
		return domain.InstallIncompatible
	}
	return domain.InstallPresent
}

func (d *adapterDriver) Spec() domain.DriverSpec {
	return domain.DriverSpec{
		ID: d.ID, DisplayName: d.DisplayName, Transport: string(d.Transport), Capabilities: d.Capabilities, AccountSpec: d.AccountSpec,
		NativeSkillDir: d.NativeSkillDir, ProtectedHomeEnvVars: d.ProtectedHomeEnvVars,
	}.Clone()
}

func (d *adapterDriver) direct() bool { return d.Capabilities.Direct }

func (d *adapterDriver) runTrust() domain.TrustLevel {
	if d.direct() {
		return domain.TrustedLocal
	}
	return domain.ProviderSandbox
}

func (d *adapterDriver) ptyAgent() bool { return d.Transport == TransportPTY && d.PTYAgent }

func (d *adapterDriver) Probe(ctx context.Context) (domain.ProviderStatus, error) {
	s := domain.ProviderStatus{DriverSpec: d.Spec(), Path: d.Path,
		Install: d.install(), Account: domain.AccountUnknown, Connectivity: domain.ConnectivityUnchecked,
		Trust: domain.TrustedLocal, CheckedAt: time.Now().UTC()}
	if d.direct() {
		s.BoundaryEnforcement, s.BoundaryReason = boundaryCapability()
	} else if d.production != nil && d.production.available() {
		s.BoundaryEnforcement = domain.BoundaryEnforced
	} else {
		s.BoundaryEnforcement, s.BoundaryReason = domain.BoundaryUnavailable, "适配器的执行边界不可用"
	}
	if s.Install != domain.InstallPresent {
		return s, ctx.Err()
	}
	s.MCPToolRoute = s.Capabilities.MCPToolRoute
	s.PTYAgent = d.ptyAgent()
	s.Models = modelChoices(slices.Clone(d.Models))
	s.Version, s.ExecutableIdentity = d.Version, d.executableIdentity
	switch {
	case d.production != nil && d.production.openCode != nil:
		s.Models = modelChoices([]domain.ProviderModel{{ID: openCodeModelPrefix + d.production.openCode.id, IsDefault: true}})
		s.Evidence = "启动时登记的本地模型 OpenCode ACP，已核验程序摘要"
	case d.direct():
		s.Evidence = "已登记为本机直接运行，执行边界以本次运行回执为准"
	case d.production != nil && !d.production.pinnedHash:
		s.Evidence = "启动时登记并完成运行时实证绑定的适配器"
	case d.production != nil && d.production.mode == adapterScoped:
		s.Evidence = "启动时登记并启用策略能力的适配器"
	case d.production != nil:
		s.Evidence = "启动时登记并绑定摘要的离线适配器"
	}
	if d.NoAccount {
		s.Account = domain.AccountNotRequired
	}
	return s, ctx.Err()
}

type adapterExecution struct {
	claim  [32]byte
	cancel chan struct{}
}

type adapterResult struct {
	nativeSessionID       string
	state                 domain.RunState
	exitCode              int
	accepted              bool
	text                  string
	reason                string
	usage                 *domain.Usage
	contextWindow         *domain.ContextWindowObservation
	promptCacheKeyApplied *bool
}

var errAdapterCancelRequested = errors.New("已请求取消提供方执行")

func ValidID(id string) bool {
	return nativeID.MatchString(id)
}

func NewAdapterDriver(d AdapterDescriptor) (AgentDriver, error) {
	if d.Capabilities.Direct && d.RuntimeDir == "" {
		return newAdapterDriver(d, nil)
	}
	if !filepath.IsAbs(d.RuntimeDir) || strings.ContainsRune(d.RuntimeDir, 0) {
		return nil, domain.Problem{Code: domain.Invalid, Message: "请为适配器指定私有运行目录，或明确启用本机直跑"}
	}
	return newAdapterDriver(d, &productionAdapter{root: filepath.Join(d.RuntimeDir, "offline")})
}

func newAdapterDriver(d AdapterDescriptor, production *productionAdapter) (AgentDriver, error) {
	if !ValidID(d.ID) || !filepath.IsAbs(d.Path) || strings.ContainsRune(d.Path, 0) || d.Timeout <= 0 {
		return nil, domain.Invalid
	}
	if d.Transport != TransportACP && d.Transport != TransportNonInteractive && d.Transport != TransportPTY {
		return nil, domain.Invalid
	}
	if (d.Capabilities.Terminal || d.PTYAgent) && d.Transport != TransportPTY {
		return nil, domain.Problem{Code: domain.Invalid, Message: "终端能力需要提供终端实现"}
	}
	if d.Transport == TransportPTY && !d.PTYAgent && (d.Capabilities.Resume || d.Capabilities.Compact || d.Capabilities.Accounts || d.Capabilities.MCPToolRoute || d.Capabilities.Workspace) {
		return nil, domain.Problem{Code: domain.Invalid, Message: "终端成员需要配置 pty-agent-v1 协议，才能接收账号、会话、工作区或工具授权"}
	}
	needsMethod := d.Transport == TransportACP && d.Capabilities.Compact
	if needsMethod != (d.ACP.CompactMethod != "") || needsMethod && !compactExtension.MatchString(d.ACP.CompactMethod) {
		return nil, domain.Problem{Code: domain.Invalid, Message: "会话压缩需要在配置中指定有效的 ACP 扩展方法"}
	}
	if d.DisplayName == "" {
		d.DisplayName = d.ID
	}
	d.Capabilities.GatedLaunch = true
	d.Capabilities.Terminal = d.Transport == TransportPTY
	d.Capabilities.OrdinaryKernel = !d.Capabilities.Direct && (runtime.GOOS == "linux" || runtime.GOOS == "darwin") &&
		(d.Transport != TransportPTY || d.PTYAgent)
	d.Args, d.Env = slices.Clone(d.Args), slices.Clone(d.Env)
	for _, arg := range d.Args {
		if strings.ContainsRune(arg, 0) {
			return nil, domain.Invalid
		}
	}
	for _, entry := range d.Env {
		name, _, ok := strings.Cut(entry, "=")
		if !ok || !homeEnvName.MatchString(name) || strings.ContainsRune(entry, 0) {
			return nil, domain.Invalid
		}
	}
	d.ProtectedHomeEnvVars = slices.Clone(d.ProtectedHomeEnvVars)
	if d.AccountSpec != nil {
		spec := *d.AccountSpec
		if spec.HomeEnvVar == "AW_SESSION_DIR" || production != nil && production.openCode != nil && spec.HomeEnvVar == "OPENCODE_DB" {
			return nil, domain.Problem{Code: domain.Invalid, Message: "账号目录变量与会话存储变量重名"}
		}
		d.AccountSpec = &spec
		if !slices.Contains(d.ProtectedHomeEnvVars, spec.HomeEnvVar) {
			d.ProtectedHomeEnvVars = append(d.ProtectedHomeEnvVars, spec.HomeEnvVar)
		}
	}
	models := modelChoices(slices.Clone(d.Models))
	if len(models) != len(d.Models) {
		return nil, domain.Problem{Code: domain.Invalid, Message: "服务商模型标识无效或重复"}
	}
	d.Models = models
	driver := &adapterDriver{
		AdapterDescriptor: d, production: production,
		active: make(map[domain.ProcessIdentity]*adapterExecution),
	}
	if file, err := executableStat(d.Path); err == nil && file.mode&unix.S_IFMT == unix.S_IFREG && file.mode&0111 != 0 {
		driver.file = file
		driver.executableIdentity = file.fingerprint()
	}
	if production != nil {
		caps := d.Capabilities
		switch {
		case caps.Direct:
			production.mode = adapterDirect
		case caps.Workspace || caps.Network || caps.MCPToolRoute || caps.Accounts || caps.Resume || caps.Compact || len(d.Args) > 0 || len(d.Env) > 0:
			production.mode = adapterScoped
		}
		driver.bindProductionExecutable()
		if production.openCode != nil {
			driver.ACP = openCodeACPSpec(openCodeModelPrefix+production.openCode.id, d.Version)
			driver.ACP.CompactMethod = d.ACP.CompactMethod
		}
	}
	if err := validateDriverSpec(driver.Spec()); err != nil {
		return nil, err
	}
	return driver.withFeatures(), nil
}

func (d *adapterDriver) Inspect(ctx context.Context, id domain.ProcessIdentity) (domain.ProcessState, error) {
	state, err := inspectProcess(ctx, id)
	if err == nil && state == domain.ProcessAbsent && d.production != nil {
		state, err = inspectSandboxMarkers(ctx, d.production.root, id)
	}
	if err == nil && state == domain.ProcessAbsent {
		d.forget(id)
	}
	return state, err
}

func (d *adapterDriver) Cancel(ctx context.Context, id domain.ProcessIdentity, claimToken string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	d.mu.Lock()
	run := d.active[id]
	if run == nil {
		d.mu.Unlock()
		state, err := d.Inspect(ctx, id)
		if err != nil || state == domain.ProcessAbsent {
			return err
		}
		return domain.PreconditionFailed
	}
	defer d.mu.Unlock()
	if claimToken == "" || run.claim != sha256.Sum256([]byte(claimToken)) {
		return domain.PreconditionFailed
	}
	if !cancelRequested(run.cancel) {
		close(run.cancel)
	}
	return nil
}

func (d *adapterDriver) Close() error {
	d.mu.Lock()
	d.closed = true
	for _, run := range d.active {
		if !cancelRequested(run.cancel) {
			close(run.cancel)
		}
	}
	d.mu.Unlock()
	return nil
}

func (d *adapterDriver) forget(id domain.ProcessIdentity) {
	d.mu.Lock()
	delete(d.active, id)
	d.mu.Unlock()
}

func cancelRequested(cancel <-chan struct{}) bool {
	select {
	case <-cancel:
		return true
	default:
		return false
	}
}

type compactAdapterDriver struct {
	*adapterDriver
}

func (d *compactAdapterDriver) Compact(ctx context.Context, req domain.RunRequest) (domain.CompactionReceipt, error) {
	ctx, cancel := context.WithTimeout(ctx, d.Timeout)
	defer cancel()
	req.Prompt, req.SystemPrompt = "", ""
	receipt, err := d.execute(ctx, req, req.BindCompaction, true)
	return compactionReceipt(req.NativeSessionID, receipt), err
}

func (d *adapterDriver) Run(ctx context.Context, req domain.RunRequest, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	return runWithActivity(ctx, req, event, d.Timeout, d.runAdapter)
}

func (d *adapterDriver) runAdapter(ctx context.Context, req domain.RunRequest, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	return d.execute(ctx, req, event, false)
}

func (d *adapterDriver) execute(ctx context.Context, req domain.RunRequest, event func(domain.ProviderEvent) error, compact bool) (domain.ExecutionReceipt, error) {
	receipt := domain.ExecutionReceipt{State: domain.RunNotStarted}
	if err := d.validateRelayWorkspace(req); err != nil {
		return receipt, err
	}
	if d.Transport == TransportPTY && !d.ptyAgent() {
		return receipt, domain.Problem{Code: domain.Unavailable, Message: "终端适配器只接受本地用户的人工终端操作"}
	}
	if !compact && (req.ClaimToken == "" || req.Prompt == "" || event == nil) || compact && req.NativeSessionID == "" ||
		req.SessionID == "" || !filepath.IsAbs(req.CWD) || strings.ContainsRune(req.CWD, 0) ||
		req.NativeScope != nil || req.WorktreeVolume != nil ||
		(req.Trust != "" && req.Trust != domain.TrustedLocal) ||
		(req.NetworkMode != "" && !req.NetworkMode.Valid()) {
		return receipt, domain.Invalid
	}
	if req.NativeSessionID != "" && (!nativeID.MatchString(req.NativeSessionID) ||
		req.ClaimToken != "" && strings.Contains(req.NativeSessionID, req.ClaimToken) ||
		req.MCPToken != "" && strings.Contains(req.NativeSessionID, req.MCPToken) ||
		!compact && !d.Capabilities.Resume) {
		return receipt, domain.Invalid
	}
	if req.MCPURL != "" || req.MCPToken != "" {
		if _, err := memberMCPBinding(req.MCPURL, req.MCPToken); err != nil || req.MCPToken != req.ClaimToken {
			return receipt, domain.Invalid
		}
		if !d.Capabilities.MCPToolRoute {
			req.MCPURL, req.MCPToken = "", ""
		}
	}
	if hasNamedAccount(req) && !d.accountAuthPresent(ctx, req.AccountHome) {
		return receipt, domain.PreconditionFailed
	}
	if event == nil {
		event = func(domain.ProviderEvent) error { return nil }
	}
	if d.Transport == TransportPTY {
		return d.runPTYAgent(ctx, req, event)
	}
	localModel := d.production != nil && d.production.openCode != nil
	if localModel {
		if req.ThinkingLevel != "" || !d.production.openCode.allows(req.Model) {
			return receipt, domain.Problem{Code: domain.Invalid, Message: "OpenCode ACP 仅使用登记的本地模型"}
		}
		if !d.production.available() {
			return receipt, domain.Problem{Code: domain.Unavailable, Message: "本地 OpenCode 需要 Linux amd64、bubblewrap 与 Landlock"}
		}
	}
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
	selection := d.boundSelection()
	var cmd *exec.Cmd
	var cleanup func()
	var launch *openCodeLaunch
	var fence *sandboxFence
	var gate *workerGate
	var err error
	if localModel {
		launch, req, err = prepareOpenCodeLaunch(ctx, d, req)
		if err != nil {
			return receipt, err
		}
		defer launch.close()
		cmd, req.CWD, gate = launch.command, launch.work, launch.gate
		if req.Boundary != nil {
			receipt.BoundaryEnforcement = domain.BoundaryEnforced
		}
		cleanup = func() { launch.remove() }
	} else {
		plan, err := d.command(ctx, req, nil)
		if err != nil {
			return receipt, err
		}
		defer plan.revoke()
		cmd, req, cleanup = plan.cmd, plan.request, plan.cleanup
		gate = plan.boundary.gate
		receipt.BoundaryEnforcement, receipt.BoundaryReason = plan.boundary.Enforcement, plan.boundary.Reason
		if !d.direct() {
			fence, err = attachPolicySandboxFence(cmd)
			if err != nil {
				cleanup()
				return receipt, err
			}
			if fence != nil {
				fence.env = plan.environment
				defer fence.close()
			}
		}
	}
	released := false
	defer func() {
		if !released {
			cleanup()
		}
	}()
	var mcp *acpMCPServer
	if d.Transport == TransportACP && req.MCPURL != "" && (launch == nil || !launch.configuredMCP) {
		mcp, err = acpLoopbackMCP(req)
		if err != nil {
			return receipt, err
		}
	}
	run := &adapterExecution{claim: sha256.Sum256([]byte(req.ClaimToken)), cancel: make(chan struct{})}
	w, err := startWorkerWire(ctx, cmd, func(e domain.ProviderEvent) error {
		id := *e.Process
		if launch != nil && launch.fence != nil {
			if err := launch.stage(id); err != nil {
				return err
			}
		}
		d.mu.Lock()
		if d.closed {
			d.mu.Unlock()
			return domain.Unavailable
		}
		receipt.Process, d.active[id] = id, run
		d.mu.Unlock()
		if err := event(domain.ProviderEvent{Process: &id, Selection: selection}); err != nil {
			return err
		}
		if cancelRequested(run.cancel) {
			return errAdapterCancelRequested
		}
		return checkExecutable()
	}, gate, scanWireFrames)
	if err != nil {
		d.forget(receipt.Process)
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
	if launch != nil && launch.fence != nil {
		err := launch.arm(ctx, receipt.Process)
		if err == nil {
			d.mu.Lock()
			switch {
			case cancelRequested(run.cancel):
				err = errAdapterCancelRequested
			case d.closed:
				err = domain.Unavailable
			default:
				err = ctx.Err()
				if err == nil {
					err = launch.fence.Permit()
				}
			}
			d.mu.Unlock()
		}
		if err != nil {
			drained := launch.drained()
			_ = launch.fence.Close()
			_, absent, _ := w.finish(nil)
			if drained && absent {
				d.forget(receipt.Process)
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
			d.mu.Lock()
			defer d.mu.Unlock()
			switch {
			case cancelRequested(run.cancel):
				return errAdapterCancelRequested
			case d.closed:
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
				d.forget(receipt.Process)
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
	var acp *acpDriver
	var onFrame func(json.RawMessage) error
	if d.Transport == TransportACP {
		acp = newACPDriver(d.ACP, w, run.cancel, req, &activity, &receipt, event)
		result, err = acp.run(req, mcp)
		if result.accepted && !compact {
			onFrame = acp.trailingFrame
		}
	} else {
		result, err = runNonInteractive(w, req, run.cancel, &activity)
	}
	exitCode, absent, frameErr := w.finish(onFrame)
	if launch != nil && launch.fence != nil {
		drained := launch.drained()
		absent = absent && drained
	} else if fence != nil {
		drained := fence.drained()
		absent = absent && drained
	}
	if absent {
		d.forget(receipt.Process)
		cleanup()
	}
	receipt.State, receipt.Reason = domain.RunUnknown, "提供方未返回可核验的终态，需对账"
	if compact && absent && (acp != nil && !acp.compactionAttempted || result.state == domain.RunNotStarted) {
		receipt.State, receipt.Reason = domain.RunNotStarted, "未能在原会话上发出压缩请求"
	}
	if ctx.Err() != nil {
		return receipt, ctx.Err()
	}
	if absent && activity.err != nil {
		return receipt, activity.err
	}
	if !absent || result.state == "" || exitCode != result.exitCode {
		if err != nil {
			return receipt, err
		}
		return receipt, protocolError
	}
	if frameErr != nil {
		return receipt, frameErr
	}
	if launch != nil && !compact && result.state == domain.RunSucceeded && !launch.delivered.Load() {
		return receipt, domain.Problem{Code: domain.Unavailable, Message: "OpenCode 未取得登记本地模型的完整流式回执"}
	}
	if acp != nil {
		if err := acp.complete(result); err != nil {
			return receipt, err
		}
	} else {
		receipt.NativeSessionID = result.nativeSessionID
		if result.accepted && !compact && receipt.AcceptedAt == nil {
			if err := acknowledge(&receipt, event); err != nil {
				return receipt, err
			}
		}
		receipt.State, receipt.Text, receipt.Reason = result.state, result.text, result.reason
		receipt.Usage = result.usage
		if window := result.contextWindow; result.state == domain.RunSucceeded && window != nil && !strings.Contains(window.Model, req.ClaimToken) {
			receipt.ContextWindow = window
		}
	}
	if receipt.State != domain.RunNotStarted {
		now := time.Now().UTC()
		receipt.FinishedAt = &now
		if err == nil && receipt.State == domain.RunSucceeded && selection.Bound() && d.install() == domain.InstallPresent {
			receipt.Provider = &domain.ProviderRunEvidence{
				Selection:             selection,
				Trust:                 d.runTrust(),
				ObservedAt:            now,
				PromptCacheKeyApplied: result.promptCacheKeyApplied,
			}
			if strings.TrimSpace(receipt.Text) != "" {
				receipt.Provider.Outcome = domain.ModelResponse
			}
		}
	}
	return receipt, err
}
