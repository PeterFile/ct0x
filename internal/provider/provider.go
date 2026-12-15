package provider

import (
	"context"
	"crypto/sha256"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"agentworkspace/internal/domain"
)

type Provider struct {
	piPath, codexPath, runtimeDir string
	bindingMu                     sync.Mutex
	bindings                      map[executableKey]*executableBinding
	observed                      map[string]*executableBinding
	choices                       map[string]domain.ProviderChoice
	piModel                       domain.PiModel
	piRouteBinding                *executableBinding
	piRoute                       *domain.PiRouteObservation
	runMu                         sync.Mutex
	codexRuns                     map[domain.ID]*codexRun
	piRuns                        map[domain.ID]*piRun
	managedRuns                   map[domain.ProcessIdentity]*adapterExecution
	closed                        bool
	claudeCacheMu                 sync.Mutex
	claudeCacheKeyRejected        map[string]bool
}

var _ domain.GatedLaunchProvider = (*Provider)(nil)

func New(piPath, codexPath, runtimeDir string) *Provider {
	return &Provider{piPath: piPath, codexPath: codexPath, runtimeDir: runtimeDir,
		codexRuns: make(map[domain.ID]*codexRun), piRuns: make(map[domain.ID]*piRun),
		managedRuns: make(map[domain.ProcessIdentity]*adapterExecution)}
}

const approvalBlocked = "运行器请求原生操作确认，当前通道无法安全转达。请在原 CLI 中确认后继续。"

var nativeID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

func (p *Provider) Run(ctx context.Context, req domain.RunRequest, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	r := domain.ExecutionReceipt{State: domain.RunNotStarted}
	if req.Prompt == "" || req.SessionID == "" {
		return r, domain.Invalid
	}
	return p.execute(ctx, req, event, false)
}

func (p *Provider) Compact(ctx context.Context, req domain.RunRequest) (domain.CompactionReceipt, error) {
	out := domain.CompactionReceipt{State: domain.CompactionFailed, NativeSessionID: req.NativeSessionID}
	if req.NativeSessionID == "" {
		return out, domain.Invalid
	}
	receipt, err := p.execute(ctx, req, req.BindCompaction, true)
	out.Process = receipt.Process
	out.Reason = receipt.Reason
	out.Provider = receipt.Provider
	switch receipt.State {
	case domain.RunSucceeded:
		out.State = domain.CompactionCompleted
	case domain.RunUnknown:
		out.State = domain.CompactionRequested
	}
	return out, err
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

func (p *Provider) execute(ctx context.Context, req domain.RunRequest, event func(domain.ProviderEvent) error, compact bool) (r domain.ExecutionReceipt, err error) {
	r.State = domain.RunNotStarted
	if req.ProviderID == "claude" && req.OrdinaryKernel {
		return r, domain.Invalid
	}
	if req.NativeScope != nil || req.WorktreeVolume != nil {
		if compact || req.NativeScope == nil || event == nil || req.CWD != req.NativeScope.WorkingDir {
			return r, domain.Invalid
		}
		if req.WorktreeVolume != nil {
			if !p.SupportsWorktreeVolumeExecution(req.ProviderID) {
				return r, domain.Invalid
			}
		} else if !p.SupportsNativeExecution(req.ProviderID) {
			return r, domain.Invalid
		}
	}
	if req.NativeSessionID != "" && !nativeID.MatchString(req.NativeSessionID) {
		return r, domain.Invalid
	}
	if !filepath.IsAbs(req.CWD) || !filepath.IsAbs(p.runtimeDir) {
		return r, domain.Invalid
	}
	if req.MCPURL != "" || req.MCPToken != "" {
		if _, err := memberMCPBinding(req.MCPURL, req.MCPToken); err != nil {
			return r, err
		}
	}
	choice := p.choice(req.ProviderID)
	path, e := p.executable(req.ProviderID, choice)
	if e != nil {
		return r, domain.Problem{Code: domain.Unavailable, Message: "找不到提供方程序"}
	}
	binding, observed := p.observedExecutable(req.ProviderID)
	if (req.ProviderID == "pi" || req.ProviderID == "claude" || req.ProviderID == "opencode") && !observed {
		if _, err := p.ProbeProvider(ctx, req.ProviderID); err != nil {
			return r, err
		}
		binding, observed = p.observedExecutable(req.ProviderID)
	}
	selection := domain.ProviderSelection{ID: req.ProviderID, Path: path}
	if observed || choice.Path != "" {
		if binding == nil || binding.selection.Path != path ||
			(choice.Path != "" && (binding.contentSHA256 == "" || choice.ContentSHA256 != binding.contentSHA256 ||
				choice.Version != binding.version())) || binding.check() != nil {
			r.Reason = executableChanged.Message
			return r, *executableChanged
		}
		if req.ProviderID != "pi" && req.MCPToken != "" && !binding.accountReady {
			if req.ProviderID == "opencode" && inspectOpenCodeCredentials(req.Model).dbCoupledOnly {
				r.Reason = openCodeDBCoupledMessage
				return r, domain.Problem{Code: domain.Unavailable, Message: openCodeDBCoupledMessage}
			}
			r.Reason = "所选提供方的账户尚未就绪，请重新检测"
			return r, domain.Problem{Code: domain.Unavailable, Message: r.Reason}
		}
		selection = binding.selection
	}
	if e := os.MkdirAll(p.runtimeDir, 0700); e != nil {
		return r, domain.Problem{Code: domain.Internal, Message: "无法创建执行目录"}
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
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
	switch req.ProviderID {
	case "codex":
		r, err = p.executeCodex(ctx, selection, binding, req, event, compact)
	case "pi":
		r, err = p.executePi(ctx, selection, binding, req, event, compact)
	case "claude":
		r, err = p.executeClaude(ctx, selection, binding, req, event, compact)
	case "opencode":
		r, err = p.executeOpenCode(ctx, selection, binding, req, event, compact)
	default:
		return r, domain.Invalid
	}
	if req.MCPToken != "" {
		r.Text = strings.ReplaceAll(r.Text, req.MCPToken, "[已脱敏]")
	}
	if err == executableChanged {
		r.Reason = executableChanged.Message
		err = *executableChanged
	}
	hasSessionOrManaged := r.NativeSessionID != "" || req.ProviderID == "claude" || req.ProviderID == "opencode"
	if r.Process.PID <= 1 || !hasSessionOrManaged || binding == nil {
		r.Provider = nil
	} else if req.ProviderID != "pi" || r.Provider != nil {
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

func (*Provider) LaunchBootID() (string, error) {
	return bootIdentity()
}

func (*Provider) GatesLaunch(id string) bool {
	_, ok := managedCLIByID(id)
	return ok
}

func (p *Provider) Inspect(ctx context.Context, want domain.ProcessIdentity) (domain.ProcessState, error) {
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

func (p *Provider) Cancel(ctx context.Context, id domain.ProcessIdentity, claimToken string) error {
	p.runMu.Lock()
	claim := sha256.Sum256([]byte(claimToken))
	if managed := p.managedRuns[id]; managed != nil {
		if managed.claim != claim {
			p.runMu.Unlock()
			return domain.PreconditionFailed
		}
		if !cancelRequested(managed.cancel) {
			close(managed.cancel)
		}
		p.runMu.Unlock()
		return nil
	}
	defer p.runMu.Unlock()
	for _, run := range p.piRuns {
		if run.identity == id {
			if run.idle != nil || run.retired || run.claim != claim {
				return domain.PreconditionFailed
			}
			run.cancelled = true
		}
	}
	for _, run := range p.codexRuns {
		if run.identity == id {
			if run.idle != nil || run.retired || run.claim != claim {
				return domain.PreconditionFailed
			}
			run.cancelled = true
		}
	}
	state, err := p.Inspect(ctx, id)
	if err != nil {
		return err
	}
	switch state {
	case domain.ProcessAbsent:
		return nil
	case domain.ProcessMatching:
		err := signalIdentity(id)
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return err
	default:
		return domain.PreconditionFailed
	}
}
