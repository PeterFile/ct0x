package provider

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"agentworkspace/internal/domain"
)

const piRebindCommand = "aw-member-rebind"
const piBindingAck = "member-binding.ack"

type nativePiRun interface {
	command() *exec.Cmd
	start(context.Context, func(domain.ProviderEvent) error) error
	activate(*wire) error
	allowModelDestination(string)
	requireWorker() error
	oauthDenied() bool
	close() (*domain.NativeWorkerReceipt, error)
}

type nativePiVolumeRun interface {
	bindControl(domain.ProcessIdentity)
	volumeWorkerStopped() bool
	volumeLease() *domain.WorktreeVolumeLease
	volumeLaunchStopped(context.Context) *domain.WorktreeVolumeLaunchStopped
}

type nativePiDarwinVerifier interface {
	verificationLease() *domain.DarwinVerificationLease
	verificationStopped(context.Context) (*domain.DarwinVerificationReceipt, bool)
}

type piRun struct {
	wire            *wire
	scope           nativeScope
	identity        domain.ProcessIdentity
	native          string
	claim           [32]byte
	dir, bindingDir string
	cleanupHome     func()
	idle            *time.Timer
	expires         time.Time
	cancelled       bool
	retired         bool
	questions       bool
	kernel          nativePiRun
	ordinary        *ordinaryPiControl
	egress          *nativeModelEgress
	nativeReceipt   *domain.NativeWorkerReceipt
	nativeCloseErr  error
}

func (p *Provider) executePi(ctx context.Context, binary domain.ProviderSelection, binding *executableBinding, req domain.RunRequest, event func(domain.ProviderEvent) error, compact bool) (domain.ExecutionReceipt, error) {
	return p.executePiWithNativeOptions(ctx, binary, binding, req, event, compact, nativePiOptions{})
}

func (p *Provider) executePiWithNativeOptions(ctx context.Context, binary domain.ProviderSelection, binding *executableBinding, req domain.RunRequest,
	event func(domain.ProviderEvent) error, compact bool, options nativePiOptions) (r domain.ExecutionReceipt, err error) {
	r.State = domain.RunNotStarted
	if strings.HasPrefix(strings.TrimSpace(req.Model), "-") {
		return r, domain.Invalid
	}
	if binding == nil {
		return r, piAccountUnavailable
	}
	account := binding.piAccount
	verifier := req.NativeScope == nil && strings.HasSuffix(req.MCPURL, domain.VerifierMCPPath)
	if compact || verifier || req.DarwinVerification != nil {
		req.OpenQuestion = nil
	}
	if verifier && account.profile != (piProfile{}) {
		account.profile.auth = piProfileRevision(account.source).auth
	}
	if !account.current() {
		r.Reason = piConfigChanged.Message
		return r, piConfigChanged
	}
	var model domain.PiModel
	if req.NativeScope != nil {
		if compact || event == nil {
			return r, domain.Invalid
		}
		account, err = nativePiAccount(binding, req)
	} else if verifier {
		model, err = binding.verifierModel(ctx, req.Model)
	} else if !binding.accountReady {
		model = binding.alternateModel(req.Model)
		if account.source == "" || !model.Valid() {
			err = piAccountUnavailable
		}
	}
	if err != nil {
		var problem domain.Problem
		if errors.As(err, &problem) {
			r.Reason = problem.Message
		}
		return r, err
	}
	override := !model.Valid() && req.Model != "" && !account.model.MatchesReference(req.Model, binding.piModels) && binding.accountReady
	resolveAtLaunch := override && !req.OrdinaryKernel && req.NativeScope == nil && account.config.path == ""
	if override && !resolveAtLaunch {
		model = binding.qualifiedPiModel(req.Model)
		if !model.Valid() {
			model, err = binding.verifierModel(ctx, req.Model)
		}
		if err != nil {
			r.Reason = err.Error()
			return r, err
		}
	}
	if model.Valid() {
		if err := binding.checkPiModelAccount(ctx, model); err != nil {
			r.Reason = err.Error()
			return r, err
		}
		if account.model != model {
			account.model = model
			account.baseURL, account.api = "", ""
			catalog, readErr := readPiCatalog(account.source)
			selected, resolveErr := catalog.resolve(model)
			if readErr != nil || resolveErr != nil || catalog.file != account.config {
				return r, piConfigChanged
			}
			account.baseURL, account.api = selected.BaseURL, selected.API
		}
	}
	scope := nativeScope{binary, binding, req.CWD, req.Model, req.ThinkingLevel, req.SystemPrompt, req.PromptCacheKey, req.MCPURL, req.NetworkMode, req.Trust}
	claim := sha256.Sum256([]byte(req.ClaimToken))
	reusable := !req.OrdinaryKernel && req.NativeScope == nil && !compact && !req.SingleUse && event != nil && req.ClaimToken != "" && req.MCPToken == req.ClaimToken && req.MCPURL != ""
	id := req.SessionID

	p.runMu.Lock()
	if p.closed {
		p.runMu.Unlock()
		return r, domain.Unavailable
	}
	run := p.piRuns[id]
	warm := false
	if run != nil {
		if !run.retired && (run.idle == nil || (req.ClaimToken != "" && run.claim == claim)) {
			p.runMu.Unlock()
			return r, domain.Conflict
		}
		warm = !run.retired && reusable && time.Now().Before(run.expires) && run.scope == scope && run.questions == (req.OpenQuestion != nil) && run.native == req.NativeSessionID
		if warm {
			run.idle.Stop()
			run.idle = nil
		} else {
			if absent, _ := p.closePi(id, run); !absent {
				p.runMu.Unlock()
				return domain.ExecutionReceipt{State: domain.RunUnknown, Process: run.identity, Reason: "提供方进程组退出未获证实，需对账"}, protocolError
			}
			run = nil
		}
	}
	if run == nil {
		run = &piRun{scope: scope, questions: req.OpenQuestion != nil}
		p.piRuns[id] = run
	}
	run.claim = claim
	p.runMu.Unlock()

	retireAfterRun := false
	defer func() {
		p.runMu.Lock()
		defer p.runMu.Unlock()
		keep := reusable && err == nil && r.State == domain.RunSucceeded && !retireAfterRun && !run.cancelled && !p.closed
		absent := false
		if keep && os.Remove(run.bindingPath()) == nil {
			run.native = r.NativeSessionID
			p.keepPi(id, run)
		} else {
			var clean bool
			absent, clean = p.closePi(id, run)
			settledAndDrained := retireAfterRun && absent && run.nativeCloseErr == nil
			if !clean && (!absent || r.State != domain.RunNotStarted) && !settledAndDrained {
				r.State = domain.RunUnknown
				r.Reason = "提供方进程组退出未获证实，需对账"
			}
		}
		if req.NativeScope != nil {
			r.NativeWorker = run.nativeReceipt
			if req.DarwinVerification != nil {
				if verifier, ok := run.kernel.(nativePiDarwinVerifier); ok && verifier.verificationLease() != nil {
					var stopped bool
					r.DarwinVerification, stopped = verifier.verificationStopped(context.WithoutCancel(ctx))
					if !stopped {
						r.State = domain.RunUnknown
						r.Reason = "macOS 验证进程组退出未获证实，需对账"
					}
				}
			} else if volume, ok := run.kernel.(nativePiVolumeRun); ok {
				r.WorktreeVolumeLease = volume.volumeLease()
				if r.State == domain.RunNotStarted && absent && run.nativeCloseErr == nil {
					if proof := volume.volumeLaunchStopped(context.WithoutCancel(ctx)); proof != nil {
						r.Process = proof.Control
						r.WorktreeVolumeLaunchStopped = proof
					}
				}
			}
			if run.nativeCloseErr != nil {
				err = errors.Join(err, run.nativeCloseErr)
			}
			if run.kernel != nil && run.kernel.oauthDenied() {
				r.Reason = "Pi 登录凭据需要在原 CLI 中重新授权"
				err = errors.Join(err, domain.Problem{Code: domain.Unavailable, Message: r.Reason})
			}
		}
		if r.State == domain.RunUnknown {
			r.ContextWindow = nil
			if r.Reason == "" {
				r.Reason = "提供方未返回可核验的终态，需对账"
			}
		}
		if r.State != domain.RunUnknown && r.State != domain.RunNotStarted {
			now := time.Now().UTC()
			r.FinishedAt = &now
		}
	}()

	if warm {
		identity := run.identity
		r.Process = identity
		if err = binding.launchGate(event)(domain.ProviderEvent{Process: &identity}); err != nil {
			return r, err
		}
		p.runMu.Lock()
		cancelled := run.cancelled || p.closed
		p.runMu.Unlock()
		if cancelled || ctx.Err() != nil {
			return r, domain.Unavailable
		}
		run.wire.ctx = ctx
	}
	var state piState
	var gateway *piLocalGateway
	for {
		if !warm {
			uncertain, startErr := p.startPi(ctx, run, req, account, event, options)
			if startErr != nil {
				if req.WorktreeVolume != nil || req.DarwinVerification != nil {
					r.Process = run.identity
				}
				if uncertain {
					r.State = domain.RunUnknown
				}
				return r, startErr
			}
			r.Process = run.identity
		}
		state, err = run.verifiedState(ctx, req, account.model, resolveAtLaunch)
		if err == nil && resolveAtLaunch {
			account.model = state.model()
			account.api, account.baseURL = "", ""
		}
		if err == nil {
			gateway, err = account.localGateway(state.Model.API, state.Model.BaseURL, false)
		}
		if err != nil {
			var problem domain.Problem
			if errors.As(err, &problem) {
				r.Reason = problem.Message
			}
			return r, err
		}
		if gateway != nil {
			if run.egress == nil || slices.Contains(run.egress.piBypass, gateway.address) {
				r.Reason = piEndpointDenied.Message
				return r, piEndpointDenied
			}
			if _, err := piResponse(run.wire, "set_auto_retry", map[string]any{"enabled": false}); err != nil {
				return r, err
			}
		} else if run.kernel != nil || (run.ordinary != nil && state.Model.BaseURL != "") {
			dest, destErr := piModelEgressDestination(state.Model.BaseURL)
			if destErr != nil {
				r.Reason = piEndpointDenied.Message
				return r, piEndpointDenied
			}
			if run.kernel != nil {
				run.kernel.allowModelDestination(dest)
			} else {
				run.ordinary.target(dest)
			}
		}
		if run.kernel != nil {
			if err := run.kernel.activate(run.wire); err != nil {
				return r, err
			}
		}
		if req.MCPToken == "" {
			break
		}
		uncertain, rebindErr := run.rebind(req.MCPToken)
		if rebindErr == nil {
			break
		}
		if uncertain {
			r.State = domain.RunUnknown
			return r, rebindErr
		}
		if !warm || rebindErr == executableChanged {
			return r, rebindErr
		}
		p.runMu.Lock()
		if run.cancelled || p.closed || ctx.Err() != nil {
			p.runMu.Unlock()
			return r, rebindErr
		}
		if absent, _ := p.closePi(id, run); !absent {
			p.runMu.Unlock()
			r.State = domain.RunUnknown
			return r, rebindErr
		}
		run = &piRun{scope: scope, claim: claim, questions: req.OpenQuestion != nil}
		p.piRuns[id] = run
		p.runMu.Unlock()
		r.Process = domain.ProcessIdentity{}
		warm = false
	}
	if err = binding.check(); err != nil {
		return r, err
	}
	if run.kernel != nil {
		if err := run.kernel.requireWorker(); err != nil {
			return r, err
		}
	}
	if !account.current() {
		r.Reason = piConfigChanged.Message
		return r, piConfigChanged
	}
	if gateway != nil {
		gateway.active.Store(true)
		run.egress.piLocal.Store(gateway)
	}
	cache := run.armPromptCache(req.PromptCacheKey)
	err = runPi(run.wire, req, state, &r, event, compact, run.kernel)
	if r.Provider != nil {
		r.Provider.PiConfigRevision = account.revision()
	}
	if gateway != nil {
		run.egress.piLocal.Store(nil)
		gateway.active.Store(false)
		failure := gateway.failure.Load()
		if failure == nil && !gateway.verified.Load() && r.State == domain.RunSucceeded {
			failure = &piModelMismatch
		}
		if failure != nil {
			r.Text = ""
			r.Reason = failure.Message
			if r.Provider != nil {
				r.Provider.Outcome = ""
				if failure == &piUnreachable {
					r.Provider.Outcome = domain.ModelNetworkFailure
				}
			}
			if r.State != domain.RunUnknown && r.State != domain.RunAborted {
				r.State = domain.RunFailed
			}
			err = errors.Join(err, *failure)
		}
	}
	applied, clean := cache.finish()
	retireAfterRun = !clean
	if r.Provider != nil && (r.Provider.Outcome == domain.ModelResponse || compact && r.State == domain.RunSucceeded) {
		r.Provider.PromptCacheKeyApplied = applied
	}
	if err == nil && !compact && (r.State == domain.RunSucceeded || r.State == domain.RunTruncated) {
		var sampleErr error
		r.ContextWindow, sampleErr = samplePiContextWindow(run.wire, state, req.ContextGeneration)
		retireAfterRun = retireAfterRun || (sampleErr != nil && !errors.Is(sampleErr, piRejected))
	}
	return r, err
}

func (r *piRun) verifiedState(ctx context.Context, req domain.RunRequest, checkedModel domain.PiModel, resolveAtLaunch bool) (piState, error) {
	state, err := readPiState(r.wire)
	if err != nil {
		return state, err
	}
	if !filepath.IsAbs(state.SessionFile) || state.IsStreaming || state.IsCompacting ||
		(req.NativeSessionID != "" && state.SessionID != req.NativeSessionID) {
		return state, protocolError
	}
	binding := r.scope.binding
	model := state.model()
	if !model.Valid() {
		return state, piModelMismatch
	}
	if resolveAtLaunch {
		if !model.MatchesReference(req.Model, binding.piModels) {
			return state, piModelMismatch
		}
		return state, binding.checkPiModelAccount(ctx, model)
	}
	if model != checkedModel {
		return state, piModelMismatch
	}
	return state, binding.check()
}

func (b *executableBinding) checkPiModelAccount(ctx context.Context, model domain.PiModel) error {
	if err := b.check(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	probeDir, err := os.MkdirTemp("", "agent-workspace-probe-")
	if err != nil {
		return domain.Problem{Code: domain.Internal, Message: "无法创建独立探测目录"}
	}
	defer os.RemoveAll(probeDir)
	status := probePiAccount(ctx, b.selection.Path, probeDir, b.piAccount.source, model)
	if err := b.check(); err != nil {
		return err
	}
	if status != domain.AccountLoggedIn {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "Pi 未确认所选厂商和模型的账户就绪，请核对 Pi 的登录状态和模型配置"}
	}
	return nil
}

func (p *Provider) startPi(ctx context.Context, run *piRun, req domain.RunRequest, account piAccountBinding, event func(domain.ProviderEvent) error,
	options nativePiOptions) (bool, error) {
	var err error
	prefix := "pi-"
	if req.DarwinVerification != nil {
		prefix = darwinPiVerifierScratchPrefix
	}
	run.dir, err = os.MkdirTemp(p.runtimeDir, prefix)
	if err != nil {
		return false, domain.Problem{Code: domain.Internal, Message: "无法创建执行记录目录"}
	}
	binding := ""
	if req.MCPToken != "" || req.NativeScope != nil {
		if req.DarwinVerification != nil {
			run.bindingDir = filepath.Join(run.dir, "binding")
			err = os.Mkdir(run.bindingDir, 0700)
		} else {
			run.bindingDir, err = os.MkdirTemp(p.runtimeDir, "pi-binding-")
		}
		if err != nil {
			return false, err
		}
		binding = run.bindingPath()
	}
	var cmd *exec.Cmd
	if req.NativeScope != nil {
		run.kernel, err = prepareNativePi(ctx, p, run, req, account, options)
		if err != nil {
			return false, err
		}
		cmd = run.kernel.command()
	} else {
		cmd, run.cleanupHome, err = p.piCommand(ctx, run, req, account, binding, options)
		if err != nil {
			return false, err
		}
		cmd.Dir = req.CWD
	}
	forward := run.scope.binding.launchGate(event)
	bind := forward
	if forward != nil {
		bind = func(e domain.ProviderEvent) error {
			p.runMu.Lock()
			run.identity = *e.Process
			if volume, ok := run.kernel.(nativePiVolumeRun); ok {
				volume.bindControl(*e.Process)
			}
			p.runMu.Unlock()
			return forward(e)
		}
	}
	w, err := startWire(ctx, cmd, bind)
	if err != nil {
		if err == executableChanged {
			return false, err
		}
		return w != nil, domain.Problem{Code: domain.Unavailable, Message: "无法启动提供方或确认其进程身份"}
	}
	p.runMu.Lock()
	run.identity = w.identity
	run.wire = w
	p.runMu.Unlock()
	if run.kernel != nil {
		if err := run.kernel.start(ctx, forward); err != nil {
			return false, err
		}
	}
	return false, nil
}

func (r *piRun) bindingPath() string {
	return filepath.Join(r.bindingDir, "member-binding")
}

func (r *piRun) writeBinding(token string) error {
	tmp, err := os.CreateTemp(r.bindingDir, ".binding-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(token)
	if err == nil {
		err = tmp.Chmod(0400)
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), r.bindingPath())
}

func (r *piRun) rebind(token string) (bool, error) {
	w := r.wire
	ctx, cancel := context.WithTimeout(w.ctx, 6*time.Second)
	defer cancel()
	parent := w.ctx
	w.ctx = ctx
	defer func() { w.ctx = parent }()

	data, err := piResponse(w, "get_commands", map[string]any{})
	if err != nil {
		return false, err
	}
	var catalog struct {
		Commands []struct{ Name, Source string }
	}
	if json.Unmarshal(data, &catalog) != nil {
		return false, protocolError
	}
	found := false
	for _, command := range catalog.Commands {
		if command.Name == piRebindCommand && command.Source == "extension" {
			found = true
			break
		}
	}
	if !found {
		return false, protocolError
	}

	ackDir := r.dir
	if r.kernel != nil {
		ackDir = r.bindingDir
	}
	ack := filepath.Join(ackDir, piBindingAck)
	if err := os.Remove(ack); err != nil && !os.IsNotExist(err) {
		return false, err
	}
	defer os.Remove(ack)
	if err := r.scope.binding.check(); err != nil {
		return false, err
	}
	if err := r.writeBinding(token); err != nil {
		return false, err
	}
	data, err = piResponse(w, "prompt", map[string]any{"message": "/" + piRebindCommand})
	var response struct{ Disposition string }
	if err != nil {
		return !errors.Is(err, piRejected), err
	}
	if json.Unmarshal(data, &response) != nil || response.Disposition != "handled" {
		return true, protocolError
	}
	confirmed, err := os.ReadFile(ack)
	if err != nil || string(confirmed) != fmt.Sprintf("%x", sha256.Sum256([]byte(token))) {
		return false, protocolError
	}
	return false, nil
}

func (p *Provider) keepPi(id domain.ID, run *piRun) {
	run.expires = time.Now().Add(nativeIdleTime)
	run.idle = time.AfterFunc(nativeIdleTime, func() {
		p.runMu.Lock()
		defer p.runMu.Unlock()
		if p.piRuns[id] == run && run.idle != nil && !time.Now().Before(run.expires) {
			p.closePi(id, run)
		}
	})
	var oldestID domain.ID
	var oldest *piRun
	idle := 0
	for key, candidate := range p.piRuns {
		if candidate.idle != nil {
			idle++
			if oldest == nil || candidate.expires.Before(oldest.expires) || (candidate.expires.Equal(oldest.expires) && key < oldestID) {
				oldestID, oldest = key, candidate
			}
		}
	}
	if idle > nativeIdleLimit {
		p.closePi(oldestID, oldest)
	}
}

func (p *Provider) closePi(id domain.ID, run *piRun) (absent, clean bool) {
	if run.idle != nil {
		run.idle.Stop()
		run.idle = nil
	}
	clean = true
	if run.wire != nil {
		clean = run.wire.close()
		run.wire = nil
	}
	if run.egress != nil && run.ordinary == nil && run.kernel == nil {
		_ = run.egress.Close()
	}
	if run.ordinary != nil {
		run.ordinary.close()
		run.ordinary = nil
	}
	absent = run.identity.PGID == 0 || errors.Is(syscall.Kill(-run.identity.PGID, 0), syscall.ESRCH)
	if run.kernel != nil {
		run.nativeReceipt, run.nativeCloseErr = run.kernel.close()
		absent = absent && (run.nativeReceipt == nil || run.nativeReceipt.Drained)
		if volume, ok := run.kernel.(nativePiVolumeRun); ok {
			absent = absent && volume.volumeWorkerStopped()
		}
		clean = clean && run.nativeCloseErr == nil
	}
	run.retired = true
	verifier, verifying := run.kernel.(nativePiDarwinVerifier)
	retainScratch := verifying && verifier.verificationLease() != nil
	if !retainScratch && run.bindingDir != "" {
		_ = os.RemoveAll(run.bindingDir)
	}
	if absent {
		if run.cleanupHome != nil {
			run.cleanupHome()
		}
		if !retainScratch {
			_ = os.RemoveAll(run.dir)
		}
		delete(p.piRuns, id)
	}
	return absent, clean && absent
}
