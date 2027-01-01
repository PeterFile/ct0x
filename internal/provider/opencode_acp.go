package provider

import (
	"context"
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

func openCodeACPSpec(model, version string) ACPSpec {
	spec := ACPSpec{agentName: openCodeAdapterName, agentVersion: version}
	if model != "" {
		spec.selectModel = func(session json.RawMessage) (string, error) {
			options, err := readACPConfig(session, true)
			if err != nil || selectACPConfig(options, "model").current != model {
				return "", errors.New("没有选中登记的本地模型")
			}
			return model, nil
		}
	}
	return spec
}

func openCodeCommand(path, cwd string, args ...string) *exec.Cmd {
	cmd := exec.Command(path, args...)
	cmd.Dir = cwd
	cmd.Env = cleanProcessEnv(append(cmd.Environ(), "PATH="+proc.UserPath()), cwd)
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
	cmd.Env = cleanProcessEnv([]string{"PATH=" + proc.UserPath(), "HOME=" + dir, "OPENCODE_DISABLE_AUTOUPDATE=1", "OPENCODE_DISABLE_MODELS_FETCH=1"}, dir)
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
	conn := acpDriver{w: w, cancel: ctx.Done()}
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

func openCodeMCPConfig(mcp *acpMCPServer) map[string]any {
	server := map[string]any{"type": "remote", "url": mcp.URL, "protocol": "legacy", "codemode": false, "headers": map[string]string{"Authorization": mcp.Headers[0].Value}}
	return map[string]any{"servers": map[string]any{mcp.Name: server}}
}

type openCodeSession struct {
	id    int
	model string
}

func (p *openCodeDriver) prepareOpenCode(turn *sessionTurn[openCodeSession], req domain.RunRequest, configDir, source string) (*exec.Cmd, *acpMCPServer, error) {
	workDir := req.CWD
	cmd := openCodeCommand(turn.scope.binary.Path, workDir, "acp")
	var mcp *acpMCPServer
	var err error
	configMCP := req.MCPURL != "" && supported(turn.scope.binary.Version, [3]int{2, 5, 1}) && os.Getenv("OPENCODE_CONFIG") == "" && os.Getenv("OPENCODE_CONFIG_CONTENT") == ""
	if req.Boundary != nil || configMCP {
		turn.dir, err = os.MkdirTemp(p.runtimeDir, "opencode-")
		if err != nil {
			return nil, nil, err
		}
	}
	dir := turn.dir
	if req.MCPURL != "" {
		mcp, err = acpLoopbackMCP(req)
		if err != nil {
			return nil, nil, err
		}
		if configMCP {
			file := filepath.Join(dir, "members.json")
			config, err := json.Marshal(map[string]any{"mcp": openCodeMCPConfig(mcp)})
			if err != nil {
				return nil, nil, err
			}
			if err := os.WriteFile(file, config, 0400); err != nil {
				return nil, nil, err
			}
			cmd.Env = append(cmd.Env, "OPENCODE_CONFIG="+file)
			mcp = nil
		}
	}
	if req.Boundary != nil {
		var roRoots []string
		if cfg := os.Getenv("OPENCODE_CONFIG"); cfg != "" {
			roRoots = append(roRoots, cfg)
		}
		roRoots = append(roRoots,
			configDir,
			hostDir("OPENCODE_CONFIG_DIR", ".opencode"),
		)
		session, err := adapterSessionDirectory(p.runtimeDir, req.ProviderID, req)
		if err != nil {
			return nil, nil, err
		}
		data := filepath.Join(dir, "opencode")
		if err := os.Mkdir(data, 0700); err != nil {
			return nil, nil, err
		}
		if err := linkProfileFiles(source, data, "auth.json"); err != nil {
			return nil, nil, err
		}
		roRoots = append(roRoots, profileReadRoots(source, "auth.json")...)
		cmd.Env = setEnvValue(cmd.Env, "XDG_DATA_HOME", dir)
		cmd.Env = setEnvValue(cmd.Env, "XDG_STATE_HOME", session)
		cmd.Env = setEnvValue(cmd.Env, "XDG_CACHE_HOME", session)
		cmd.Env = setEnvValue(cmd.Env, "OPENCODE_DB", filepath.Join(session, "opencode.db"))
		rwRoots := []string{dir, workDir, session}
		res, wrapErr := wrapBoundaryCommand(cmd, req.Boundary, boundaryLaunch{
			PolicyDir:       dir,
			ExecutableFiles: turn.scope.binding.files,
			ReadOnlyRoots:   roRoots,
			WritableRoots:   rwRoots,
		})
		if wrapErr != nil {
			return nil, nil, wrapErr
		}
		turn.boundary = res
	}
	return cmd, mcp, nil
}

func (p *openCodeDriver) runOpenCodePlatform(ctx context.Context, selection domain.ProviderSelection, binding *executableBinding, hostCfg openCodeHostConfig, req domain.RunRequest, event func(domain.ProviderEvent) error, probe *openCodeProbe) (r domain.ExecutionReceipt, err error) {
	r.State = domain.RunNotStarted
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
	configDir := filepath.Join(hostDir("XDG_CONFIG_HOME", ".config"), "opencode")
	source := filepath.Join(hostDir("XDG_DATA_HOME", ".local", "share"), "opencode")
	turn, err := p.acquire(ctx, selection, binding, req, event, false,
		os.Getenv("OPENCODE_CONFIG"), filepath.Join(configDir, "opencode.json"), filepath.Join(configDir, "opencode.jsonc"),
		filepath.Join(source, "auth.json"), filepath.Join(workDir, "opencode.json"), filepath.Join(workDir, "opencode.jsonc"),
		filepath.Join(hostDir("OPENCODE_CONFIG_DIR", ".opencode"), "opencode.json"), filepath.Join(hostDir("OPENCODE_CONFIG_DIR", ".opencode"), "opencode.jsonc"))
	if err != nil {
		return r, err
	}
	defer turn.finish(&r, &err)
	var cmd *exec.Cmd
	var mcp *acpMCPServer
	if !turn.warm {
		cmd, mcp, err = p.prepareOpenCode(turn, req, configDir, source)
		if err != nil {
			return r, err
		}
	}
	if err = turn.open(cmd, scanWireFrames, &r); err != nil {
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
	activity := activitySink{token: req.MCPToken, cwd: workDir, event: event}
	acp := newACPDriver(openCodeACPSpec("", selection.Version), turn.wire, turn.claim.cancel, req, &activity, &r, event)
	var res adapterResult
	var turnErr error
	if turn.warm {
		if acp.containsSecret(req.NativeSessionID) {
			return r, domain.Invalid
		}
		acp.id, acp.model, acp.session = turn.state.id, turn.state.model, req.NativeSessionID
		res, turnErr = acp.prompt(req)
		acp.questions.close()
	} else {
		res, turnErr = acp.run(req, mcp)
	}
	keep := r.NativeSessionID != "" && r.NativeSessionID == acp.session && acp.text.Len() > 0 && turn.parkStream(res, &activity, turnErr)
	if keep {
		turn.state = openCodeSession{id: acp.id, model: acp.model}
	} else {
		var trailing func(json.RawMessage) error
		if res.accepted {
			trailing = acp.trailingFrame
		}
		exitCode, absent, frameErr := turn.drain(trailing)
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
	}
	if err := acp.complete(res); err != nil {
		return r, err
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
