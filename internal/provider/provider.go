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
	"strings"
	"sync"
	"syscall"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/proc"
)

type Provider struct {
	piPath, codexPath, runtimeDir string
	bindingMu                     sync.Mutex
	bindings                      map[executableKey]executableBinding
	choices                       map[string]domain.ProviderBinary
	runMu                         sync.Mutex
	codexRuns                     map[domain.ID]*codexRun
	piRuns                        map[domain.ID]*piRun
	closed                        bool
}

var _ domain.Provider = (*Provider)(nil)

func New(piPath, codexPath, runtimeDir string) *Provider {
	return &Provider{piPath: piPath, codexPath: codexPath, runtimeDir: runtimeDir,
		codexRuns: make(map[domain.ID]*codexRun), piRuns: make(map[domain.ID]*piRun)}
}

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
	receipt, err := p.execute(ctx, req, nil, true)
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

func (p *Provider) execute(ctx context.Context, req domain.RunRequest, event func(domain.ProviderEvent) error, compact bool) (r domain.ExecutionReceipt, err error) {
	r.State = domain.RunNotStarted
	if req.NativeSessionID != "" && !nativeID.MatchString(req.NativeSessionID) {
		return r, domain.Invalid
	}
	if !filepath.IsAbs(req.CWD) || !filepath.IsAbs(p.runtimeDir) {
		return r, domain.Invalid
	}
	if req.MCPURL != "" || req.MCPToken != "" {
		endpoint, e := url.Parse(req.MCPURL)
		if e != nil || endpoint.Scheme != "http" || endpoint.User != nil || endpoint.Fragment != "" ||
			endpoint.RawQuery != "" || (endpoint.Path != domain.MemberMCPPath && endpoint.Path != domain.VerifierMCPPath) ||
			!mcpLoopback(endpoint.Hostname()) || req.MCPToken == "" || strings.ContainsAny(req.MCPToken, "\r\n\x00") {
			return r, domain.Invalid
		}
	}
	choice := p.choice(req.ProviderID)
	path, e := p.executable(req.ProviderID, choice)
	if e != nil {
		return r, domain.Problem{Code: domain.Unavailable, Message: "找不到提供方程序"}
	}
	if e := os.MkdirAll(p.runtimeDir, 0700); e != nil {
		return r, domain.Problem{Code: domain.Internal, Message: "无法创建执行目录"}
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	if ctx.Err() != nil {
		return r, ctx.Err()
	}
	binding := p.executableBinding(req.ProviderID, path)
	if choice.Path != "" {
		version := strings.TrimPrefix(binding.selection.Version, "codex-cli ")
		metadata := proc.Version(ctx, req.ProviderID, path, proc.MetadataOnly)
		if !binding.selection.Bound() || choice.Version != "" && choice.Version != version ||
			(binding.fromMetadata || metadata != "") && metadata != version {
			return r, domain.Problem{Code: domain.Unavailable, Message: "所选提供方版本尚未通过检测或已经变化"}
		}
	}
	if event != nil && binding.selection.Bound() {
		forward := event
		event = func(e domain.ProviderEvent) error {
			if binding.current() {
				e.Selection = binding.selection
			}
			return forward(e)
		}
	}
	if req.ProviderID == "codex" {
		r, err = p.executeCodex(ctx, binding.selection, req, event, compact)
	} else {
		r, err = p.executePi(ctx, binding.selection, req, event, compact)
	}
	if r.Process.PID <= 1 || r.NativeSessionID == "" || !binding.selection.Bound() || !binding.current() {
		r.Provider = nil
	} else {
		if r.Provider == nil {
			r.Provider = &domain.ProviderRunEvidence{ObservedAt: time.Now().UTC()}
		}
		r.Provider.Selection = binding.selection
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
	defer p.runMu.Unlock()
	claim := sha256.Sum256([]byte(claimToken))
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
