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
	"strings"
	"sync"
	"syscall"
	"time"

	"agentworkspace/internal/domain"
)

type Provider struct {
	piPath, codexPath, runtimeDir string
	codexMu                       sync.Mutex
	codexRuns                     map[domain.ID]*codexRun
	closed                        bool
}

var _ domain.Provider = (*Provider)(nil)

func New(piPath, codexPath, runtimeDir string) *Provider {
	return &Provider{piPath: piPath, codexPath: codexPath, runtimeDir: runtimeDir, codexRuns: make(map[domain.ID]*codexRun)}
}

var nativeID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

func (p *Provider) executable(id string) (string, error) {
	var path string
	switch id {
	case "pi":
		path = p.piPath
	case "codex":
		path = p.codexPath
	default:
		return "", domain.Invalid
	}
	if path == "" {
		path = id
	}
	path, err := exec.LookPath(path)
	if err != nil {
		return "", err
	}
	return filepath.Abs(path)
}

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
			endpoint.RawQuery != "" || endpoint.Path != "/api/v1/member-tools/mcp" ||
			!mcpLoopback(endpoint.Hostname()) || req.MCPToken == "" || strings.ContainsAny(req.MCPToken, "\r\n\x00") {
			return r, domain.Invalid
		}
	}
	path, e := p.executable(req.ProviderID)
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
	if req.ProviderID == "codex" {
		return p.executeCodex(ctx, path, req, event, compact)
	}
	dir, e := os.MkdirTemp(p.runtimeDir, req.ProviderID+"-")
	if e != nil {
		return r, domain.Problem{Code: domain.Internal, Message: "无法创建执行记录目录"}
	}
	cmd, cleanup, e := p.piCommand(path, dir, req, false)
	if cleanup != nil {
		defer cleanup()
	}
	if e != nil {
		return r, e
	}
	cmd.Dir = req.CWD
	wire, e := startWire(ctx, cmd)
	if e != nil {
		if wire != nil {
			r.State = domain.RunUnknown
		}
		return r, domain.Problem{Code: domain.Unavailable, Message: "无法启动提供方或确认其进程身份"}
	}
	r.Process = wire.identity
	defer func() {
		if !wire.close() {
			r.State = domain.RunUnknown
			r.FinishedAt = nil
			r.Reason = "提供方进程组退出未获证实，需对账"
		}
		if r.State != domain.RunUnknown && r.State != domain.RunNotStarted {
			now := time.Now().UTC()
			r.FinishedAt = &now
		}
	}()
	if event != nil {
		if e := event(domain.ProviderEvent{Process: &wire.identity}); e != nil {
			return r, e
		}
	}
	err = runPi(wire, req, &r, event, compact)
	if err != nil && r.State == domain.RunUnknown {
		r.Reason = "提供方未返回可核验的终态，需对账"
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
	p.codexMu.Lock()
	defer p.codexMu.Unlock()
	for _, run := range p.codexRuns {
		if run.identity == id {
			if run.idle != nil || run.retired || run.claim != sha256.Sum256([]byte(claimToken)) {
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
