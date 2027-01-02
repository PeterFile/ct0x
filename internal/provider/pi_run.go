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
	"time"

	"agentworkspace/internal/domain"
)

const piRebindCommand = "aw-member-rebind"
const piBindingAck = "member-binding.ack"

type piRun sessionWorker[struct{}]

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
	files := profilePaths(account.source, piProfileLinks...)
	files = append(files, profilePaths(account.source, "auth.json", "settings.json", "extensions", "packages", "npm/node_modules")...)
	files = append(files, filepath.Join(req.CWD, "AGENTS.md"), filepath.Join(req.CWD, ".pi", "settings.json"))
	turn, err := p.acquire(ctx, binary, binding, req, event, !account.named, files...)
	if err != nil {
		return r, err
	}
	run := (*piRun)(turn.sessionWorker)
	signalled, retireAfterRun := false, false
	turn.claim.interrupt = func(ctx context.Context) error {
		if cancelRequested(turn.claim.cancel) {
			return nil
		}
		sent, err := signalProcess(ctx, run.identity)
		if err == nil {
			close(turn.claim.cancel)
			signalled = sent
		}
		return err
	}
	defer func() {
		if retireAfterRun || req.MCPToken != "" && run.bindingDir != "" && os.Remove(run.bindingPath()) != nil {
			turn.reusable = false
		}
		turn.finish(&r, &err)
		if signalled && run.identity.PID == 0 && r.AcceptedAt != nil &&
			(r.State == domain.RunAborted || r.State == domain.RunUnknown && r.Reason == "") {
			r.State, r.Text, r.Reason = domain.RunAborted, "", "本轮已中断，已确认 Pi 进程组退出"
			err = nil
		}
		finishNativeReceipt(&r)
	}()

	var state piState
	for {
		if err = p.startPi(turn, req, account, &r); err != nil {
			return r, err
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
		if !turn.warm || rebindErr == executableChanged {
			return r, rebindErr
		}
		p.forget(run.identity, turn.claim)
		if cancelRequested(turn.claim.cancel) || p.isClosed() || ctx.Err() != nil {
			return r, rebindErr
		}
		if !turn.dispose() {
			r.State = domain.RunUnknown
			return r, rebindErr
		}
		r.Process = domain.ProcessIdentity{}
		turn.warm = false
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
			turn.steering = active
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
	if req.ThinkingLevel != "" && state.ThinkingLevel != req.ThinkingLevel {
		return state, domain.Problem{Code: domain.PreconditionFailed, Message: "Pi 未确认所选思考等级，请检查当前模型支持的等级"}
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

func (p *piDriver) startPi(turn *sessionTurn[struct{}], req domain.RunRequest, account piAccountBinding, r *domain.ExecutionReceipt) error {
	if turn.warm {
		return turn.open(nil, scanPiFrames, r)
	}
	run := (*piRun)(turn.sessionWorker)
	var err error
	run.dir, err = os.MkdirTemp(p.runtimeDir, "pi-")
	if err != nil {
		return domain.Problem{Code: domain.Internal, Message: "无法创建执行记录目录"}
	}
	binding := ""
	if req.MCPToken != "" {
		run.bindingDir, err = os.MkdirTemp(p.runtimeDir, "pi-binding-")
		if err != nil {
			return err
		}
		binding = run.bindingPath()
	}
	cmd, err := p.piCommand(run, req, account, binding)
	if err != nil {
		return err
	}
	return turn.open(cmd, scanPiFrames, r)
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

func (p *piDriver) Close() error {
	return errors.Join(p.sessionPool.Close(), p.routes.close())
}
