package provider

import (
	"context"
	"crypto/sha256"
	"errors"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"agentworkspace/internal/domain"
)

const approvalBlocked = "Agent 请求原生操作确认，当前通道无法安全转达。请在原 CLI 中确认后继续。"

var nativeID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

type cliExecutor interface {
	Probe(context.Context) (domain.ProviderStatus, error)
	executeCLI(context.Context, domain.ProviderSelection, *executableBinding, domain.RunRequest, func(domain.ProviderEvent) error, bool) (domain.ExecutionReceipt, error)
}

func (p *cliBinary) compact(ctx context.Context, req domain.RunRequest, driver cliExecutor) (domain.CompactionReceipt, error) {
	if req.NativeSessionID == "" {
		return domain.CompactionReceipt{State: domain.CompactionFailed}, domain.Invalid
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	receipt, err := p.run(ctx, req, req.BindCompaction, driver, true)
	return compactionReceipt(req.NativeSessionID, receipt), err
}

func compactionReceipt(session string, receipt domain.ExecutionReceipt) domain.CompactionReceipt {
	out := domain.CompactionReceipt{
		State: domain.CompactionFailed, NativeSessionID: session,
		Process: receipt.Process, Reason: receipt.Reason, Provider: receipt.Provider, Accounting: receipt.Accounting,
	}
	switch receipt.State {
	case domain.RunSucceeded:
		out.State = domain.CompactionCompleted
	case domain.RunUnknown:
		out.State = domain.CompactionRequested
	}
	return out
}

func mcpLoopback(host string) bool {
	ip := net.ParseIP(host)
	return ip.IsLoopback() && (strings.HasPrefix(host, "127.") || host == "::1")
}

func memberMCPEndpoint(raw string) (*url.URL, error) {
	endpoint, err := url.Parse(raw)
	if err != nil || !mcpLoopback(endpoint.Hostname()) {
		return nil, domain.Invalid
	}
	port, err := strconv.ParseUint(endpoint.Port(), 10, 16)
	if err != nil || port == 0 {
		return nil, domain.Invalid
	}
	authority := net.JoinHostPort(endpoint.Hostname(), strconv.FormatUint(port, 10))
	if raw != "http://"+authority+domain.MemberMCPPath {
		return nil, domain.Invalid
	}
	return endpoint, nil
}

func memberMCPBinding(raw, token string) (*url.URL, error) {
	if token == "" || strings.ContainsAny(token, "\r\n\x00") {
		return nil, domain.Invalid
	}
	return memberMCPEndpoint(raw)
}

func (p *cliBinary) run(ctx context.Context, req domain.RunRequest, event func(domain.ProviderEvent) error, driver cliExecutor, compact bool) (r domain.ExecutionReceipt, err error) {
	r.State = domain.RunNotStarted
	if req.ProviderID != p.spec.ID || !compact && (req.Prompt == "" || req.SessionID == "") {
		return r, domain.Invalid
	}
	if req.NativeScope != nil || req.WorktreeVolume != nil || req.OrdinaryKernel || req.Boundary != nil && req.Boundary.Relay != nil {
		return r, domain.Invalid
	}
	if req.NativeSessionID != "" && !nativeID.MatchString(req.NativeSessionID) {
		return r, domain.Invalid
	}
	if !filepath.IsAbs(req.CWD) || !filepath.IsAbs(p.runtimeDir) {
		return r, domain.Invalid
	}
	if err := validateRunBoundary(req.Boundary); err != nil {
		return r, err
	}
	choice := p.choice()
	path, e := p.executable(choice)
	if e != nil {
		return r, domain.Problem{Code: domain.Unavailable, Message: "找不到提供方程序"}
	}
	binding, observed := p.observedExecutable()
	if !observed && !p.allowMetadataLaunch {
		if _, err := driver.Probe(ctx); err != nil {
			return r, err
		}
		binding, observed = p.observedExecutable()
	}
	selection := domain.ProviderSelection{ID: req.ProviderID, Path: path}
	_, modelAccount := driver.(domain.ModelAccountProvider)
	if observed || choice.Path != "" {
		if binding == nil || binding.selection.Path != path ||
			(choice.Path != "" && (binding.contentSHA256 == "" || choice.ContentSHA256 != binding.contentSHA256 ||
				choice.Version != binding.version)) || binding.check() != nil {
			r.Reason = executableChanged.Message
			return r, *executableChanged
		}
		if !modelAccount && req.MCPToken != "" && req.AccountID == "" && !binding.accountReady {
			r.Reason = "所选提供方的账户尚未就绪，请重新检测"
			return r, domain.Problem{Code: domain.Unavailable, Message: r.Reason}
		}
		selection = binding.selection
	}
	if e := os.MkdirAll(p.runtimeDir, 0700); e != nil {
		return r, domain.Problem{Code: domain.Internal, Message: "无法创建执行目录"}
	}
	if ctx.Err() != nil {
		return r, ctx.Err()
	}
	if event != nil && binding != nil {
		forward := event
		event = func(e domain.ProviderEvent) error {
			e.Selection = selection
			return forward(e)
		}
	}
	r, err = driver.executeCLI(ctx, selection, binding, req, event, compact)
	if req.MCPToken != "" {
		r.Text = strings.ReplaceAll(r.Text, req.MCPToken, "[已脱敏]")
	}
	if err == executableChanged {
		r.Reason = executableChanged.Message
		err = *executableChanged
	}
	if r.Process.PID <= 1 || binding == nil || p.requireSession && r.NativeSessionID == "" {
		r.Provider = nil
	} else if !modelAccount || r.Provider != nil {
		if r.Provider == nil {
			r.Provider = &domain.ProviderRunEvidence{ObservedAt: time.Now().UTC()}
		}
		r.Provider.Selection = selection
		if r.Provider.Trust == "" {
			r.Provider.Trust = domain.TrustedLocal
		}
	}
	return r, err
}

func acknowledge(r *domain.ExecutionReceipt, event func(domain.ProviderEvent) error) error {
	now := time.Now().UTC()
	r.AcceptedAt = &now
	if event != nil {
		return event(domain.ProviderEvent{AcceptedAt: &now, NativeSessionID: r.NativeSessionID})
	}
	return nil
}

func identify(pid int) (domain.ProcessIdentity, error) {
	boot, err := bootIdentity()
	if err != nil {
		return domain.ProcessIdentity{}, err
	}
	pgid, err := syscall.Getpgid(pid)
	if err != nil {
		return domain.ProcessIdentity{}, err
	}
	start, err := processStart(pid)
	return domain.ProcessIdentity{PID: pid, PGID: pgid, BootID: boot, StartedAt: start}, err
}

func (*cliBinary) Inspect(ctx context.Context, want domain.ProcessIdentity) (domain.ProcessState, error) {
	return inspectProcess(ctx, want)
}

func inspectProcess(ctx context.Context, want domain.ProcessIdentity) (domain.ProcessState, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if want.PID <= 1 || want.PID != want.PGID || want.BootID == "" || want.StartedAt == "" {
		return domain.ProcessMismatch, nil
	}
	boot, err := bootIdentity()
	if err != nil {
		return "", err
	}
	if boot != want.BootID {
		return domain.ProcessMismatch, nil
	}
	live, err := identify(want.PID)
	switch {
	case err == nil && live == want:
		return domain.ProcessMatching, nil
	case err == nil:
		return domain.ProcessMismatch, nil
	case errors.Is(err, syscall.ESRCH), errors.Is(err, os.ErrNotExist):
		switch err := syscall.Kill(-want.PGID, 0); {
		case errors.Is(err, syscall.ESRCH):
			return domain.ProcessAbsent, nil
		case err == nil, errors.Is(err, syscall.EPERM):
			return domain.ProcessMismatch, nil
		default:
			return "", err
		}
	default:
		return "", err
	}
}

func cancelProcess(ctx context.Context, id domain.ProcessIdentity) error {
	_, err := signalProcess(ctx, id)
	return err
}

func signalProcess(ctx context.Context, id domain.ProcessIdentity) (bool, error) {
	state, err := inspectProcess(ctx, id)
	if err != nil {
		return false, err
	}
	switch state {
	case domain.ProcessAbsent:
		return false, nil
	case domain.ProcessMatching:
		err := signalIdentity(id)
		if errors.Is(err, syscall.ESRCH) {
			return false, nil
		}
		return err == nil, err
	default:
		return false, domain.PreconditionFailed
	}
}

func confirmProcessAbsent(ctx context.Context, id domain.ProcessIdentity) error {
	state, err := inspectProcess(ctx, id)
	if err != nil {
		return err
	}
	if state == domain.ProcessAbsent {
		return nil
	}
	return domain.PreconditionFailed
}

type managedProcesses struct {
	runMu       sync.Mutex
	managedRuns map[domain.ProcessIdentity]*adapterExecution
	closed      bool
}

func newManagedProcesses() managedProcesses {
	return managedProcesses{managedRuns: make(map[domain.ProcessIdentity]*adapterExecution)}
}

func (p *managedProcesses) startManaged(ctx context.Context, cmd *exec.Cmd, gate *workerGate, binding *executableBinding, claimToken string, event func(domain.ProviderEvent) error, receipt *domain.ExecutionReceipt) (*wire, *adapterExecution, error) {
	run := &adapterExecution{claim: sha256.Sum256([]byte(claimToken)), cancel: make(chan struct{})}
	w, err := startWorkerWire(ctx, cmd, binding.launchGate(func(e domain.ProviderEvent) error {
		id := *e.Process
		p.runMu.Lock()
		if p.closed {
			p.runMu.Unlock()
			return domain.Unavailable
		}
		receipt.Process = id
		p.managedRuns[id] = run
		p.runMu.Unlock()
		if event != nil {
			if err := event(domain.ProviderEvent{Process: &id, Selection: binding.selection}); err != nil {
				return err
			}
		}
		if cancelRequested(run.cancel) {
			return errAdapterCancelRequested
		}
		return nil
	}), gate, scanWireFrames)
	if err != nil {
		p.forget(receipt.Process, run)
	}
	return w, run, err
}

func (p *managedProcesses) forget(id domain.ProcessIdentity, run *adapterExecution) {
	p.runMu.Lock()
	defer p.runMu.Unlock()
	if p.managedRuns[id] == run {
		delete(p.managedRuns, id)
	}
}

func (p *managedProcesses) Cancel(ctx context.Context, id domain.ProcessIdentity, claimToken string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.runMu.Lock()
	defer p.runMu.Unlock()
	run := p.managedRuns[id]
	if run == nil {
		return confirmProcessAbsent(ctx, id)
	}
	if run.claim != sha256.Sum256([]byte(claimToken)) {
		return domain.PreconditionFailed
	}
	if !cancelRequested(run.cancel) {
		close(run.cancel)
	}
	return nil
}

func (p *managedProcesses) Close() error {
	p.runMu.Lock()
	defer p.runMu.Unlock()
	p.closed = true
	for _, run := range p.managedRuns {
		if !cancelRequested(run.cancel) {
			close(run.cancel)
		}
	}
	return nil
}
