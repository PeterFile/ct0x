package provider

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/proc"
)

func openCodeCommand(path, cwd string, args ...string) *exec.Cmd {
	cmd := exec.Command(path, args...)
	cmd.Dir = cwd
	cmd.Env = append(cmd.Environ(), "PATH="+proc.UserPath())
	return cmd
}

func openCodeProbeCommand(path, cwd string, args ...string) *exec.Cmd {
	cmd := openCodeCommand(path, cwd, args...)
	cmd.Env = append(cmd.Env, "OPENCODE_DISABLE_AUTOUPDATE=1", "OPENCODE_DISABLE_MODELS_FETCH=1")
	return cmd
}

func probeOpenCodeVersionOffline(ctx context.Context, path string, binding *executableBinding) string {
	if binding == nil || binding.check() != nil {
		return ""
	}
	dir, err := os.MkdirTemp("", "aw-oc-version-")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(dir)
	cmd := openCodeCommand(path, dir, "--version")
	cmd.Env = []string{"PATH=" + proc.UserPath(), "HOME=" + dir, "OPENCODE_DISABLE_AUTOUPDATE=1", "OPENCODE_DISABLE_MODELS_FETCH=1"}
	out, err := runClaudeCapture(ctx, claudeSandboxLaunch{cmd: cmd})
	if err != nil || binding.check() != nil {
		return ""
	}
	return openCodeVersionExtract.FindString(string(out))
}

func observeOpenCodeACP(ctx context.Context, cmd *exec.Cmd, binding *executableBinding, work string, hostCfg openCodeHostConfig, probe *openCodeProbe) (acpInitialization, error) {
	w, err := startWire(ctx, cmd, binding.launchGate(nil))
	if err != nil {
		return acpInitialization{}, err
	}
	stop := context.AfterFunc(ctx, w.killGroup)
	defer stop()
	conn := acpConnection{w: w, cancel: ctx.Done()}
	init, initErr := conn.initialize(true)
	configured := false
	if initErr == nil && init.protocolVersion == acpVersion && init.name == openCodeAdapterName && hostCfg.usesConfiguredModel() {
		var session json.RawMessage
		params := map[string]any{"cwd": work, "mcpServers": []acpMCPServer{}}
		if err := conn.call("session/new", params, &session); err == nil {
			options, err := readACPConfig(session, true)
			if err == nil && probe != nil {
				probe.models = acpModels(options)
			}
			model := selectACPConfig(options, "model")
			configured = err == nil && (hostCfg.matchesConfiguredModel(model.current) || hostCfg.defaultModel == "" && slices.ContainsFunc(model.values, hostCfg.matchesConfiguredModel))
		}
	}
	exit, absent, _ := w.finish(nil)
	if !absent || exit != 0 {
		return acpInitialization{}, domain.Unavailable
	}
	if configured && probe != nil && probe.account != domain.AccountLoggedIn {
		probe.account = domain.AccountNotRequired
	}
	return init, initErr
}

func (p *Provider) runOpenCodePlatform(ctx context.Context, selection domain.ProviderSelection, binding *executableBinding, hostCfg openCodeHostConfig, req domain.RunRequest, event func(domain.ProviderEvent) error, probe *openCodeProbe) (domain.ExecutionReceipt, error) {
	r := domain.ExecutionReceipt{State: domain.RunNotStarted}
	workDir := req.CWD
	if probe != nil {
		cmd := openCodeProbeCommand(selection.Path, workDir, "acp")
		if !hostCfg.usesConfiguredModel() {
			account := openCodeProbeCommand(selection.Path, workDir, "auth", "list", "--standalone", "--format", "json")
			if body, err := runClaudeCapture(ctx, claudeSandboxLaunch{cmd: account}); err == nil {
				probe.account = openCodeAccountStatus(body)
			}
		}
		init, err := observeOpenCodeACP(ctx, cmd, binding, workDir, hostCfg, probe)
		probe.mcp = err == nil && init.protocolVersion == acpVersion && init.name == openCodeAdapterName && init.version == selection.Version && init.httpMCP
		return r, err
	}
	cmd := openCodeCommand(selection.Path, workDir, "acp")
	var mcp *acpMCPServer
	if req.MCPURL != "" {
		var err error
		mcp, err = acpLoopbackMCP(req)
		if err != nil {
			return r, err
		}
		if supported(selection.Version, [3]int{2, 5, 1}) && os.Getenv("OPENCODE_CONFIG") == "" && os.Getenv("OPENCODE_CONFIG_CONTENT") == "" {
			dir, err := os.MkdirTemp(p.runtimeDir, "opencode-")
			if err != nil {
				return r, err
			}
			defer os.RemoveAll(dir)
			file := filepath.Join(dir, "members.json")
			server := map[string]any{"type": "remote", "url": mcp.URL, "protocol": "legacy", "codemode": false, "headers": map[string]string{"Authorization": mcp.Headers[0].Value}}
			config, err := json.Marshal(map[string]any{"mcp": map[string]any{"servers": map[string]any{mcp.Name: server}}})
			if err != nil {
				return r, err
			}
			if err := os.WriteFile(file, config, 0400); err != nil {
				return r, err
			}
			cmd.Env = append(cmd.Env, "OPENCODE_CONFIG="+file)
			mcp = nil
		}
	}
	execRun := &adapterExecution{claim: sha256.Sum256([]byte(req.ClaimToken)), cancel: make(chan struct{})}
	w, err := startWire(ctx, cmd, binding.launchGate(func(e domain.ProviderEvent) error {
		id := *e.Process
		p.runMu.Lock()
		if p.closed {
			p.runMu.Unlock()
			return domain.Unavailable
		}
		r.Process = id
		p.managedRuns[id] = execRun
		p.runMu.Unlock()
		if event != nil {
			if err := event(domain.ProviderEvent{Process: &id, Selection: selection}); err != nil {
				return err
			}
		}
		if cancelRequested(execRun.cancel) {
			return errAdapterCancelRequested
		}
		return binding.check()
	}))
	forgetRun := func() {
		if r.Process.PID == 0 {
			return
		}
		p.runMu.Lock()
		if p.managedRuns[r.Process] == execRun {
			delete(p.managedRuns, r.Process)
		}
		p.runMu.Unlock()
	}
	if err != nil {
		forgetRun()
		if errors.Is(err, errAdapterCancelRequested) {
			now := time.Now().UTC()
			r.State, r.FinishedAt = domain.RunAborted, &now
			return r, nil
		}
		if r.Process.PID == 0 {
			return r, domain.Problem{Code: domain.Unavailable, Message: "无法启动 OpenCode 或确认其进程身份"}
		}
		return r, err
	}
	hasClaim := func(value string) bool { return req.ClaimToken != "" && strings.Contains(value, req.ClaimToken) }
	activity := activitySink{token: req.MCPToken, cwd: workDir, event: func(e domain.ProviderEvent) error {
		if event == nil {
			return nil
		}
		e.Selection = selection
		return event(e)
	}}
	var acp acpConnection
	accept := func() error {
		if nativeID.MatchString(acp.session) && !hasClaim(acp.session) {
			r.NativeSessionID = acp.session
		}
		return acknowledge(&r, event)
	}
	acp = acpConnection{
		w: w, cancel: execRun.cancel, accept: accept, activity: &activity,
		generation: req.ContextGeneration,
	}
	res, turnErr := acp.run(req, mcp)
	var onFrame func(json.RawMessage) error
	if res.accepted {
		onFrame = acp.trailingFrame
	}
	exitCode, absent, frameErr := w.finish(onFrame)
	if absent {
		forgetRun()
	}
	if ctx.Err() != nil {
		r.State, r.Reason = domain.RunUnknown, "OpenCode 执行超时或上下文取消，等待对账"
		return r, ctx.Err()
	}
	if activity.err != nil {
		r.State, r.Reason = domain.RunUnknown, "OpenCode 活动回执失败，需对账"
		return r, activity.err
	}
	if !absent || res.state == "" || exitCode != res.exitCode {
		r.State, r.Reason = domain.RunUnknown, "OpenCode 未返回可核验的终态，需对账"
		if turnErr != nil {
			return r, turnErr
		}
		return r, protocolError
	}
	if frameErr != nil {
		r.State, r.Reason = domain.RunUnknown, "OpenCode 未返回可核验的终态，需对账"
		return r, frameErr
	}
	if res.accepted && r.AcceptedAt == nil {
		if err := accept(); err != nil {
			return r, err
		}
	}
	r.State, r.Text, r.Reason = res.state, acp.text.String(), res.reason
	if r.Text == "" {
		r.Text = res.text
	}
	if req.MCPToken != "" {
		r.Text = strings.ReplaceAll(r.Text, req.MCPToken, "[已脱敏]")
	}
	acp.recordPromptUsage(&r)
	if window := acp.contextWindow; r.State == domain.RunSucceeded && window != nil &&
		window.NativeSessionID == r.NativeSessionID && !hasClaim(window.Model) {
		r.ContextWindow = window
	}
	now := time.Now().UTC()
	r.FinishedAt = &now
	if turnErr == nil && r.State == domain.RunSucceeded && selection.Bound() {
		r.Provider = &domain.ProviderRunEvidence{
			Selection:             selection,
			Trust:                 domain.TrustedLocal,
			ObservedAt:            now,
			PromptCacheKeyApplied: res.promptCacheKeyApplied,
		}
		if strings.TrimSpace(r.Text) != "" {
			r.Provider.Outcome = domain.ModelResponse
		}
	}
	return r, turnErr
}
