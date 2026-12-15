package provider

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"agentworkspace/internal/domain"
)

const nativeIdleLimit = 8
const nativeIdleTime = 2 * time.Minute

type nativeScope struct {
	binary                                             domain.ProviderSelection
	binding                                            *executableBinding
	cwd, model, effort, instructions, cacheKey, mcpURL string
	networkMode                                        domain.NetworkMode
	trust                                              domain.TrustLevel
}

type nativeCodexRun interface {
	command() *exec.Cmd
	start(context.Context, func(domain.ProviderEvent) error) error
	requireWorker() error
	close() (*domain.NativeWorkerReceipt, error)
}

type codexNativeController interface {
	bindControl(domain.ProcessIdentity)
}

type codexVolumeRun interface {
	volumeLease() *domain.WorktreeVolumeLease
	volumeLaunchStopped(context.Context) *domain.WorktreeVolumeLaunchStopped
}

type codexRun struct {
	profile   string
	protocol  codexProtocol
	steering  *codexSteering
	identity  domain.ProcessIdentity
	claim     [32]byte
	cancelled bool
	retired   bool
}

func (p *Provider) executeCodex(ctx context.Context, binary domain.ProviderSelection, binding *executableBinding, req domain.RunRequest, event func(domain.ProviderEvent) error, compact bool) (r domain.ExecutionReceipt, err error) {
	r.State = domain.RunNotStarted
	run := &codexRun{claim: sha256.Sum256([]byte(req.ClaimToken)), steering: newCodexSteering(binding, req, compact)}
	p.runMu.Lock()
	if p.closed {
		p.runMu.Unlock()
		return r, domain.Unavailable
	}
	if prior := p.codexRuns[req.SessionID]; prior != nil && (!prior.retired || !p.closeCodex(req.SessionID, prior)) {
		p.runMu.Unlock()
		return r, domain.Conflict
	}
	p.codexRuns[req.SessionID] = run
	p.runMu.Unlock()
	defer func() {
		p.runMu.Lock()
		if !p.closeCodex(req.SessionID, run) {
			r.State = domain.RunUnknown
		}
		p.runMu.Unlock()
		switch r.State {
		case domain.RunUnknown:
			r.ContextWindow = nil
			r.Reason = "提供方未返回可核验的终态，需对账"
		case domain.RunNotStarted:
		default:
			now := time.Now().UTC()
			r.FinishedAt = &now
		}
	}()

	profile, err := os.MkdirTemp(p.runtimeDir, "codex-")
	if err != nil {
		return r, err
	}
	run.profile = profile
	cmd, err := codexCommand(binary.Path, profile, p.runtimeDir, req)
	if err != nil {
		return r, err
	}
	w, err := startWire(ctx, cmd, binding.launchGate(event))
	if err != nil {
		if w != nil {
			r.State = domain.RunUnknown
		}
		if err == executableChanged {
			return r, err
		}
		return r, domain.Problem{Code: domain.Unavailable, Message: "无法启动提供方或确认其进程身份"}
	}
	run.protocol = codexProtocol{w: w, steering: run.steering}
	p.runMu.Lock()
	run.identity = w.identity
	p.runMu.Unlock()
	r.Process = w.identity
	err = runCodex(&run.protocol, req, &r, event, compact, false)
	return r, err
}

func (p *Provider) SupportsWorktreeVolumeExecution(id string) bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	if id == "pi" {
		binding, _ := p.observedExecutable(id)
		return nativePiCandidate(binding)
	}
	return false
}

func clearCodexVolumeEnvironment(dir string, session domain.ID) error {
	if runtime.GOOS != "darwin" {
		return nil
	}
	link := filepath.Join(codexHome(dir, session), "environments.toml")
	stale, err := os.Readlink(link)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return protocolError
	}
	stage := filepath.Dir(stale)
	prior := filepath.Dir(stage)
	if !filepath.IsAbs(stale) || filepath.Clean(stale) != stale || filepath.Base(stale) != "environments.toml" ||
		filepath.Base(stage) != "control" || !strings.HasPrefix(filepath.Base(prior), "codex-") ||
		filepath.Dir(prior) != filepath.Dir(dir) {
		return protocolError
	}
	return os.Remove(link)
}

func (p *Provider) closeCodex(id domain.ID, run *codexRun) bool {
	if run.protocol.w != nil {
		run.protocol.w.close()
		run.protocol.w = nil
	}
	clean := run.identity.PGID == 0 || errors.Is(syscall.Kill(-run.identity.PGID, 0), syscall.ESRCH)
	run.retired = true
	if clean && run.profile != "" {
		_ = os.RemoveAll(run.profile)
	}
	if clean && p.codexRuns[id] == run {
		delete(p.codexRuns, id)
	}
	return clean
}

func (p *Provider) Close() error {
	p.runMu.Lock()
	defer p.runMu.Unlock()
	p.closed = true
	for _, run := range p.managedRuns {
		if !cancelRequested(run.cancel) {
			close(run.cancel)
		}
	}
	var err error
	for id, run := range p.codexRuns {
		if run.retired && !p.closeCodex(id, run) {
			err = protocolError
		}
	}
	for id, run := range p.piRuns {
		if run.idle != nil || run.retired {
			if absent, _ := p.closePi(id, run); !absent {
				err = protocolError
			}
		}
	}
	return err
}
