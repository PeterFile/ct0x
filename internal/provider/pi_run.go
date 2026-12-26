package provider

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"agentworkspace/internal/domain"
)

const nativeIdleLimit = 8
const piIdleTime = 5 * time.Minute
const piRebindCommand = "aw-member-rebind"
const piBindingAck = "member-binding.ack"

type nativeScope struct {
	binary                                             domain.ProviderSelection
	binding                                            *executableBinding
	cwd, model, effort, instructions, cacheKey, mcpURL string
	networkMode                                        domain.NetworkMode
	trust                                              domain.TrustLevel
	boundaryKey                                        string
}

type piRun struct {
	wire            *wire
	steering        *turnSteering
	scope           nativeScope
	identity        domain.ProcessIdentity
	native          string
	claim           [32]byte
	dir, bindingDir string
	boundary        boundaryResult
	idle            *time.Timer
	expires         time.Time
	cancelled       bool
	signalled       bool
	retired         bool
	questions       bool
}

func (p *piDriver) executeCLI(ctx context.Context, binary domain.ProviderSelection, binding *executableBinding, req domain.RunRequest, event func(domain.ProviderEvent) error, compact bool) (r domain.ExecutionReceipt, err error) {
	r.State = domain.RunNotStarted
	if strings.HasPrefix(strings.TrimSpace(req.Model), "-") {
		return r, domain.Invalid
	}
	if binding == nil {
		return r, piAccountUnavailable
	}
	if req.AccountID != "" {
		binding, err = binding.namedPiBinding(ctx, req)
		if err != nil {
			r.Reason = "无法确认指定 Pi 账号的模型和登录状态，请检查账号配置"
			return r, err
		}
	}
	pi := binding.pi()
	account := pi.account
	if compact {
		req.OpenQuestion = nil
	}
	if !account.current() {
		r.Reason = piConfigChanged.Message
		return r, piConfigChanged
	}
	var model domain.ConnectionModel
	if !binding.accountReady {
		model = pi.alternateModel(req.Model)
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
	override := !model.Valid() && req.Model != "" && !account.model.MatchesReference(req.Model, pi.models) && binding.accountReady
	resolveAtLaunch := override && account.config.path == ""
	if override && !resolveAtLaunch {
		model = pi.qualifiedModel(req.Model)
		if !model.Valid() {
			model, err = binding.piAccountModel(ctx, req.Model)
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
	scope := nativeScope{binary, binding, req.CWD, req.Model, req.ThinkingLevel, req.SystemPrompt, req.PromptCacheKey, req.MCPURL, req.NetworkMode, req.Trust, req.Boundary.Fingerprint()}
	claim := sha256.Sum256([]byte(req.ClaimToken))
	reusable := !account.named && !compact && !req.SingleUse && event != nil && req.ClaimToken != "" && req.MCPToken == req.ClaimToken && req.MCPURL != ""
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
			settledAndDrained := retireAfterRun && absent
			if run.signalled && absent && r.Process == run.identity && r.AcceptedAt != nil &&
				(r.State == domain.RunAborted || r.State == domain.RunUnknown && r.Reason == "") {
				r.State, r.Text, r.Reason = domain.RunAborted, "", "本轮已中断，已确认 Pi 进程组退出"
				err = nil
			} else if !clean && (!absent || r.State != domain.RunNotStarted) && !settledAndDrained {
				if r.State == domain.RunNotStarted {
					r.WriteEvidence = domain.WriteInputNotSent
				}
				r.State = domain.RunUnknown
				r.Reason = "提供方进程组退出未获证实，需对账"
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
		r.BoundaryEnforcement, r.BoundaryReason = run.boundary.Enforcement, run.boundary.Reason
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
	for {
		if !warm {
			uncertain, startErr := p.startPi(ctx, run, req, account, event)
			r.BoundaryEnforcement, r.BoundaryReason = run.boundary.Enforcement, run.boundary.Reason
			if startErr != nil {
				if req.WorktreeVolume != nil || run.boundary.gate != nil && uncertain {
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
		if err == nil && !resolveAtLaunch && account.baseURL != "" && (account.baseURL != state.Model.BaseURL || account.api != state.Model.API) {
			err = piConfigChanged
		}
		if err != nil {
			var problem domain.Problem
			if errors.As(err, &problem) {
				r.Reason = problem.Message
			}
			return r, err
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
	if !account.current() {
		r.Reason = piConfigChanged.Message
		return r, piConfigChanged
	}
	cache := run.armPromptCache(req.PromptCacheKey)
	var steering *piSteering
	if state.canSteer() {
		if active := newTurnSteering(binding, req, compact, "rpc"); active != nil {
			steering = &piSteering{turnSteering: active, runtimeDir: p.runtimeDir}
			p.runMu.Lock()
			run.steering = active
			p.runMu.Unlock()
		}
	}
	err = runPi(run.wire, req, state, &r, event, compact, steering)
	if r.Provider != nil {
		r.Provider.Connection.ConfigRevision = account.revision()
	}
	applied, clean := cache.finish()
	retireAfterRun = !clean || steering != nil && steering.uncertain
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

func (r *piRun) verifiedState(ctx context.Context, req domain.RunRequest, checkedModel domain.ConnectionModel, resolveAtLaunch bool) (piState, error) {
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
		if !model.MatchesReference(req.Model, binding.pi().models) {
			return state, piModelMismatch
		}
		return state, binding.checkPiModelAccount(ctx, model)
	}
	if model != checkedModel {
		return state, piModelMismatch
	}
	return state, binding.check()
}

func (b *executableBinding) checkPiModelAccount(ctx context.Context, model domain.ConnectionModel) error {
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
	account := b.pi().account
	status := probePiAccount(ctx, b, probeDir, account.source, model, account.named)
	if err := b.check(); err != nil {
		return err
	}
	if status != domain.AccountLoggedIn {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "Pi 未确认所选厂商和模型的账户就绪，请核对 Pi 的登录状态和模型配置"}
	}
	return nil
}

func (p *piDriver) startPi(ctx context.Context, run *piRun, req domain.RunRequest, account piAccountBinding, event func(domain.ProviderEvent) error) (bool, error) {
	var err error
	run.dir, err = os.MkdirTemp(p.runtimeDir, "pi-")
	if err != nil {
		return false, domain.Problem{Code: domain.Internal, Message: "无法创建执行记录目录"}
	}
	binding := ""
	if req.MCPToken != "" {
		run.bindingDir, err = os.MkdirTemp(p.runtimeDir, "pi-binding-")
		if err != nil {
			return false, err
		}
		binding = run.bindingPath()
	}
	cmd, err := p.piCommand(run, req, account, binding)
	if err != nil {
		return false, err
	}
	forward := run.scope.binding.launchGate(event)
	bind := forward
	if forward != nil {
		bind = func(e domain.ProviderEvent) error {
			p.runMu.Lock()
			run.identity = *e.Process
			p.runMu.Unlock()
			return forward(e)
		}
	}
	w, err := startWorkerWire(ctx, cmd, bind, run.boundary.gate, scanPiFrames)
	if err != nil {
		if err == executableChanged {
			return w != nil, err
		}
		return w != nil, domain.Problem{Code: domain.Unavailable, Message: "无法启动提供方或确认其进程身份"}
	}
	p.runMu.Lock()
	run.identity = w.identity
	run.wire = w
	p.runMu.Unlock()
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

	ack := filepath.Join(r.dir, piBindingAck)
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

func (p *piDriver) keepPi(id domain.ID, run *piRun) {
	run.expires = time.Now().Add(piIdleTime)
	run.idle = time.AfterFunc(piIdleTime, func() {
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

func (p *piDriver) closePi(id domain.ID, run *piRun) (absent, clean bool) {
	if run.idle != nil {
		run.idle.Stop()
		run.idle = nil
	}
	clean = true
	if run.wire != nil {
		clean = run.wire.close()
		run.wire = nil
	}
	absent = run.identity.PGID == 0 || errors.Is(syscall.Kill(-run.identity.PGID, 0), syscall.ESRCH)
	run.retired = true
	if run.bindingDir != "" {
		_ = os.RemoveAll(run.bindingDir)
	}
	if absent {
		_ = os.RemoveAll(run.dir)
		delete(p.piRuns, id)
	}
	return absent, clean && absent
}

func (p *piDriver) Cancel(ctx context.Context, id domain.ProcessIdentity, claimToken string) error {
	p.runMu.Lock()
	defer p.runMu.Unlock()
	for _, run := range p.piRuns {
		if run.identity != id || id.PID <= 1 {
			continue
		}
		if run.idle != nil || run.retired || run.claim != sha256.Sum256([]byte(claimToken)) {
			return domain.PreconditionFailed
		}
		run.cancelled = true
		signalled, err := signalProcess(ctx, id)
		run.signalled = run.signalled || signalled
		return err
	}
	return confirmProcessAbsent(ctx, id)
}

func (p *piDriver) Close() error {
	p.runMu.Lock()
	p.closed = true
	var err error
	for id, run := range p.piRuns {
		if run.idle != nil || run.retired {
			if absent, _ := p.closePi(id, run); !absent {
				err = protocolError
			}
		}
	}
	p.runMu.Unlock()
	return errors.Join(err, p.routes.close())
}
