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

var ordinaryCodexUnavailable = domain.Problem{Code: domain.Unavailable, Message: "无法在内核沙箱启动普通 Codex 会话"}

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

type codexDarwinVerificationRun interface {
	verificationStopped(context.Context) (*domain.DarwinVerificationReceipt, bool)
}

type ordinaryCodexLaunch struct {
	command *exec.Cmd
	current func() bool
	close   func(bool) error
}

type codexRun struct {
	questions bool
	protocol  codexProtocol
	steering  *codexSteering
	dir       string
	identity  domain.ProcessIdentity
	scope     nativeScope
	claim     [32]byte
	cancelled bool
	retired   bool
	idle      *time.Timer
	expires   time.Time
}

func (p *Provider) executeCodex(ctx context.Context, binary domain.ProviderSelection, binding *executableBinding, req domain.RunRequest, event func(domain.ProviderEvent) error, compact bool) (r domain.ExecutionReceipt, err error) {
	r.State = domain.RunNotStarted
	if req.OrdinaryKernel && (req.NativeScope != nil || binding == nil || (event == nil && !compact) || !binary.Bound()) {
		return r, ordinaryCodexUnavailable
	}
	scope := nativeScope{binary, binding, req.CWD, req.Model, req.ThinkingLevel, req.SystemPrompt, req.PromptCacheKey, req.MCPURL, req.NetworkMode, req.Trust}
	bind := binding.launchGate(event)
	claim := sha256.Sum256([]byte(req.ClaimToken))
	reusable := !req.OrdinaryKernel && req.NativeScope == nil && !compact && !req.SingleUse && req.ClaimToken != "" && req.MCPToken == req.ClaimToken && req.MCPURL != ""
	p.runMu.Lock()
	if p.closed {
		p.runMu.Unlock()
		return r, domain.Unavailable
	}
	run := p.codexRuns[req.SessionID]
	warm := false
	if run != nil && run.retired {
		if !p.closeCodex(req.SessionID, run) {
			p.runMu.Unlock()
			return domain.ExecutionReceipt{State: domain.RunUnknown, Process: run.identity, Reason: "提供方进程组退出未获证实，需对账"}, protocolError
		}
		run = nil
	}
	if run != nil {
		if run.idle == nil || (req.ClaimToken != "" && run.claim == claim) {
			p.runMu.Unlock()
			return r, domain.Conflict
		}
		warm = reusable && run.scope == scope && run.questions == (req.OpenQuestion != nil) && run.protocol.thread == req.NativeSessionID && run.claim != claim
		run.idle.Stop()
		run.idle = nil
		if !warm {
			if !p.closeCodex(req.SessionID, run) {
				p.runMu.Unlock()
				return domain.ExecutionReceipt{State: domain.RunUnknown, Process: run.identity, Reason: "提供方进程组退出未获证实，需对账"}, protocolError
			}
			run = nil
		}
	}
	if run == nil {
		run = &codexRun{scope: scope, questions: req.OpenQuestion != nil}
		p.codexRuns[req.SessionID] = run
	}
	run.claim = claim
	run.steering = newCodexSteering(binding, req, compact)
	p.runMu.Unlock()

	var native nativeCodexRun
	var ordinary *ordinaryCodexLaunch
	defer func() {
		p.runMu.Lock()
		if ordinary != nil {
			stopped := p.closeCodex(req.SessionID, run)
			if !stopped {
				r.State = domain.RunUnknown
			}
			err = errors.Join(err, ordinary.close(stopped))
			p.runMu.Unlock()
		} else if native != nil {
			controlStopped := p.closeCodex(req.SessionID, run)
			if !controlStopped {
				r.State = domain.RunUnknown
			}
			p.runMu.Unlock()
			stopped, stopErr := native.close()
			r.NativeWorker = stopped
			if volume, ok := native.(codexVolumeRun); ok && req.WorktreeVolume != nil {
				r.WorktreeVolumeLease = volume.volumeLease()
				if stopErr != nil {
					r.State = domain.RunUnknown
				} else if controlStopped && r.State == domain.RunNotStarted {
					if proof := volume.volumeLaunchStopped(context.WithoutCancel(ctx)); proof != nil {
						r.Process = proof.Control
						r.WorktreeVolumeLaunchStopped = proof
					}
				}
			}
			removeScratch := controlStopped && (stopped != nil && stopped.Drained || stopped == nil && stopErr == nil)
			if req.DarwinVerification != nil {
				var proof *domain.DarwinVerificationReceipt
				var confirmed bool
				if verification, ok := native.(codexDarwinVerificationRun); ok && controlStopped {
					proof, confirmed = verification.verificationStopped(context.WithoutCancel(ctx))
				}
				if !confirmed {
					r.State = domain.RunUnknown
				} else {
					r.DarwinVerification = proof
				}
				removeScratch = confirmed && proof == nil
			}
			if removeScratch {
				stopErr = errors.Join(stopErr, os.RemoveAll(run.dir))
			} else {
				_ = os.Remove(filepath.Join(run.dir, "control", "config.toml"))
			}
			if stopErr != nil {
				if stopped != nil && !stopped.Drained {
					r.State = domain.RunUnknown
				}
				err = errors.Join(err, stopErr)
			}
		} else {
			if reusable && r.State == domain.RunSucceeded && err == nil && !run.cancelled && !p.closed {
				if e := os.Remove(filepath.Join(run.dir, "config.toml")); e == nil {
					p.keepCodex(req.SessionID, run)
				} else if !p.closeCodex(req.SessionID, run) {
					r.State = domain.RunUnknown
				}
			} else if !p.closeCodex(req.SessionID, run) {
				r.State = domain.RunUnknown
			} else if req.OrdinaryKernel && run.dir != "" {
				err = errors.Join(err, os.RemoveAll(run.dir))
			}
			p.runMu.Unlock()
		}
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

	for {
		if e := ctx.Err(); e != nil {
			return r, e
		}
		if warm {
			r.Process = run.identity
			if bind != nil {
				identity := run.identity
				if e := bind(domain.ProviderEvent{Process: &identity}); e != nil {
					return r, e
				}
			}
			if e := codexConfig(run.dir, req); e != nil {
				return r, e
			}
			run.protocol.w.ctx = ctx
		} else {
			dir, e := os.MkdirTemp(p.runtimeDir, "codex-")
			if e != nil {
				return r, e
			}
			run.dir = dir
			var cmd *exec.Cmd
			if req.NativeScope != nil {
				native, e = prepareNativeCodex(ctx, binary, dir, req)
				if e != nil {
					return r, e
				}
				cmd = native.command()
			} else if req.OrdinaryKernel {
				ordinary, e = prepareOrdinaryCodex(ctx, binding, dir, req)
				if e != nil {
					return r, e
				}
				cmd = ordinary.command
				req.CWD = cmd.Dir
			} else {
				if e := clearCodexVolumeEnvironment(dir, req.SessionID); e != nil {
					return r, e
				}
				cmd, e = codexCommand(binary.Path, dir, req)
				if e != nil {
					return r, e
				}
				cmd.Dir = req.CWD
			}
			controlBind := bind
			if ordinary != nil {
				controlBind = func(event domain.ProviderEvent) error {
					if !ordinary.current() {
						return executableChanged
					}
					if err := bind(event); err != nil {
						return err
					}
					if !ordinary.current() {
						return executableChanged
					}
					return nil
				}
			}
			if controller, ok := native.(codexNativeController); ok && bind != nil {
				controlBind = func(event domain.ProviderEvent) error {
					if event.Process != nil {
						controller.bindControl(*event.Process)
					}
					return bind(event)
				}
			}
			w, e := startWire(ctx, cmd, controlBind)
			if e != nil {
				if w != nil {
					r.State = domain.RunUnknown
				}
				if e == executableChanged {
					return r, e
				}
				return r, domain.Problem{Code: domain.Unavailable, Message: "无法启动提供方或确认其进程身份"}
			}
			run.protocol = codexProtocol{w: w, steering: run.steering}
			p.runMu.Lock()
			run.identity = w.identity
			p.runMu.Unlock()
			r.Process = run.identity
			if native != nil {
				if e := native.start(ctx, bind); e != nil {
					return r, e
				}
				run.protocol.requireWorker = native.requireWorker
			}
		}

		r.Process = run.identity
		err = runCodex(&run.protocol, req, &r, event, compact, warm)
		if ordinary != nil && err != nil && r.NativeSessionID == "" && r.State == domain.RunNotStarted {
			err = ordinaryCodexUnavailable
		}
		if !warm || err == nil || r.State != domain.RunNotStarted {
			return r, err
		}
		p.runMu.Lock()
		if run.cancelled || ctx.Err() != nil || p.closed || !p.closeCodex(req.SessionID, run) {
			p.runMu.Unlock()
			return r, err
		}
		run = &codexRun{scope: scope, claim: claim}
		p.codexRuns[req.SessionID] = run
		p.runMu.Unlock()
		warm = false
	}
}

func (p *Provider) SupportsWorktreeVolumeExecution(id string) bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	if id == "pi" {
		binding, _ := p.observedExecutable(id)
		return nativePiCandidate(binding)
	}
	return id == "codex"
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

func (p *Provider) keepCodex(id domain.ID, run *codexRun) {
	run.expires = time.Now().Add(nativeIdleTime)
	run.idle = time.AfterFunc(nativeIdleTime, func() {
		p.runMu.Lock()
		defer p.runMu.Unlock()
		if p.codexRuns[id] == run && run.idle != nil && !time.Now().Before(run.expires) {
			p.closeCodex(id, run)
		}
	})
	idle := 0
	var oldestID domain.ID
	var oldest *codexRun
	for key, candidate := range p.codexRuns {
		if candidate.idle == nil {
			continue
		}
		idle++
		if oldest == nil || candidate.expires.Before(oldest.expires) || (candidate.expires.Equal(oldest.expires) && key < oldestID) {
			oldestID, oldest = key, candidate
		}
	}
	if idle > nativeIdleLimit {
		p.closeCodex(oldestID, oldest)
	}
}

func (p *Provider) closeCodex(id domain.ID, run *codexRun) bool {
	if run.idle != nil {
		run.idle.Stop()
		run.idle = nil
	}
	if run.protocol.w != nil {
		run.protocol.w.close()
		run.protocol.w = nil
	}
	clean := run.identity.PGID == 0 || errors.Is(syscall.Kill(-run.identity.PGID, 0), syscall.ESRCH)
	if run.dir != "" {
		link := filepath.Join(codexHome(run.dir, id), "config.toml")
		if target, err := os.Readlink(link); err == nil && target == filepath.Join(run.dir, "config.toml") {
			_ = os.Remove(link)
		}
		_ = os.Remove(filepath.Join(run.dir, "config.toml"))
	}
	run.retired = true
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
		if (run.idle != nil || run.retired) && !p.closeCodex(id, run) {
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
