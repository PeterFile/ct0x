package provider

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/localsandbox"
	"agentworkspace/internal/proc"
)

func probeOpenCodeVersionOffline(ctx context.Context, _ string, binding *executableBinding) string {
	if !localsandbox.OfflineAvailable() || binding == nil || len(binding.files) == 0 {
		return ""
	}
	dir, err := os.MkdirTemp("/tmp", "aw-oc-ver-")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(dir)
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	work := filepath.Join(dir, "work")
	privateDir := filepath.Join(dir, "profile")
	for _, sub := range []string{work, privateDir} {
		if err := os.Mkdir(sub, 0700); err != nil {
			return ""
		}
	}
	bin := binding.selection.Path
	proxySock := filepath.Join(dir, "probe.sock")
	proxy, port, err := startLinuxAdapterProxy(ctx, proxySock, adapterProxyConfig{})
	if err != nil {
		return ""
	}
	defer proxy.Close()
	sSpec := localsandbox.Spec{
		WorkingDir:    work,
		PrivateDir:    privateDir,
		ReadOnlyRoots: []string{filepath.Dir(bin)},
		WritableRoots: []string{work},
	}
	cmd, err := localsandbox.CommandWithPrivateLoopback(bin, []string{"acp"}, sSpec, localsandbox.PrivateLoopback{
		Socket: proxySock, Port: port, Tunnel: true,
	})
	if err != nil {
		return ""
	}
	fence, err := attachPolicySandboxFence(cmd)
	if err != nil {
		return ""
	}
	defer fence.close()
	fence.env = []string{
		"XDG_CONFIG_HOME=" + privateDir, "XDG_DATA_HOME=" + privateDir,
		"XDG_CACHE_HOME=" + privateDir, "XDG_STATE_HOME=" + privateDir,
		"OPENCODE_DISABLE_AUTOUPDATE=true", "OPENCODE_DISABLE_MODELS_FETCH=true",
		"OPENCODE_DISABLE_DEFAULT_PLUGINS=true", "DO_NOT_TRACK=1",
	}
	init, err := observeLinuxOpenCodeACP(ctx, claudeSandboxLaunch{cmd: cmd, fence: fence}, binding, "", openCodeHostConfig{}, nil)
	if err != nil || init.protocolVersion != acpVersion || init.name != openCodeAdapterName {
		return ""
	}
	return openCodeVersionExtract.FindString(init.version)
}

func observeLinuxOpenCodeACP(ctx context.Context, launch claudeSandboxLaunch, binding *executableBinding, work string, hostCfg openCodeHostConfig, probe *openCodeProbe) (acpInitialization, error) {
	w, err := startWire(ctx, launch.cmd, binding.launchGate(nil))
	if err != nil {
		return acpInitialization{}, err
	}
	if err := launch.fence.armAndPermit(ctx, nil); err != nil {
		launch.fence.drained()
		_, _, _ = w.finish(nil)
		return acpInitialization{}, err
	}
	conn := acpConnection{w: w, cancel: ctx.Done()}
	init, initErr := conn.initialize(true)
	configured := false
	if initErr == nil && init.protocolVersion == acpVersion && init.name == openCodeAdapterName && hostCfg.usesConfiguredModel() {
		var session json.RawMessage
		params := map[string]any{"cwd": work, "mcpServers": []acpMCPServer{}}
		if err := conn.call("session/new", params, &session); err == nil {
			options, err := readACPConfig(session, true)
			model := selectACPConfig(options, "model")
			configured = err == nil && (hostCfg.matchesConfiguredModel(model.current) || hostCfg.defaultModel == "" && slices.ContainsFunc(model.values, hostCfg.matchesConfiguredModel))
		}
	}
	exit, absent, _ := w.finish(nil)
	if !launch.fence.drained() || !absent || exit != 0 {
		return acpInitialization{}, domain.Unavailable
	}
	if configured && probe != nil && probe.account != domain.AccountLoggedIn {
		probe.account = domain.AccountNotRequired
	}
	return init, initErr
}

func (p *Provider) runOpenCodePlatform(ctx context.Context, selection domain.ProviderSelection, binding *executableBinding, hostCfg openCodeHostConfig, req domain.RunRequest, event func(domain.ProviderEvent) error, probe *openCodeProbe) (domain.ExecutionReceipt, error) {
	r := domain.ExecutionReceipt{State: domain.RunNotStarted}
	if !localsandbox.OfflineAvailable() {
		return r, domain.Problem{Code: domain.Unavailable, Message: "此系统不支持 Linux 内核沙箱"}
	}
	workDir, err := filepath.EvalSymlinks(req.CWD)
	if err != nil {
		return r, domain.Unavailable
	}
	runtimeRoot := p.runtimeDir
	if probe != nil {
		runtimeRoot = filepath.Dir(workDir)
	}
	rtDir, err := os.MkdirTemp(runtimeRoot, "opencode-")
	if err != nil {
		return r, err
	}
	cleanRuntime := true
	defer func() {
		if cleanRuntime {
			_ = os.RemoveAll(rtDir)
		}
	}()
	if resolved, err := filepath.EvalSymlinks(rtDir); err == nil {
		rtDir = resolved
	}
	privateDir := filepath.Join(rtDir, "profile")
	xdgCfg := filepath.Join(privateDir, "opencode-config")
	xdgData := filepath.Join(privateDir, "opencode-data")
	xdgCache := filepath.Join(privateDir, "opencode-cache")
	xdgState := filepath.Join(privateDir, "opencode-state")
	sessDir := filepath.Join(privateDir, "sess")
	for _, sub := range []string{
		privateDir,
		filepath.Join(xdgCfg, "opencode"),
		filepath.Join(xdgData, "opencode"),
		xdgCache, xdgState, sessDir,
	} {
		if err := os.MkdirAll(sub, 0700); err != nil {
			return r, err
		}
	}

	proxyCfg := adapterProxyConfig{
		modelHTTPSHosts:     hostCfg.httpsHosts,
		openCodeModel:       hostCfg.httpModel,
		modelLoopbackTarget: hostCfg.loopbackTarget,
		allowPublicEgress:   req.NetworkMode == domain.NetworkPublicEgress,
	}
	if probe != nil {
		proxyCfg = adapterProxyConfig{}
	}
	var mcp *acpMCPServer
	var acpReq = req
	if req.MCPURL != "" {
		proxyCfg.mcpURL = req.MCPURL
		proxyCfg.mcpToken = req.MCPToken
	}
	proxyPort := linuxAdapterProxyPort
	if target := hostCfg.httpTarget(); target != nil && target.Port() != "" {
		if parsed, parseErr := strconv.ParseUint(target.Port(), 10, 16); parseErr == nil && parsed > 0 {
			proxyPort = uint16(parsed)
		}
	}
	proxySock := filepath.Join(rtDir, "opencode-proxy.sock")
	proxy, err := startLinuxAdapterProxyWithPort(ctx, proxySock, proxyPort, proxyCfg)
	if err != nil {
		return r, err
	}
	defer func() { _ = proxy.Close() }()
	proxyAddr := "127.0.0.1:" + strconv.Itoa(int(proxyPort))
	if req.MCPURL != "" {
		parsedMCP, parseErr := url.Parse(req.MCPURL)
		if parseErr != nil {
			return r, domain.Invalid
		}
		acpReq.MCPURL = "http://" + proxyAddr + parsedMCP.Path
		mcp, err = acpLoopbackMCP(acpReq)
		if err != nil {
			return r, err
		}
	}

	var roBinds []localsandbox.ReadOnlyBind
	if hostCfg.authJSONReal != "" {
		roBinds = append(roBinds, localsandbox.ReadOnlyBind{
			Source: hostCfg.authJSONReal,
			Target: filepath.Join(xdgData, "opencode", "auth.json"),
		})
	}
	if hostCfg.configJSONReal != "" {
		roBinds = append(roBinds, localsandbox.ReadOnlyBind{
			Source: hostCfg.configJSONReal,
			Target: filepath.Join(xdgCfg, "opencode", "opencode.json"),
		})
	}
	var containerSystemPrompt string
	if req.SystemPrompt != "" {
		hostSystemPrompt := filepath.Join(rtDir, "system.md")
		if err := os.WriteFile(hostSystemPrompt, []byte(req.SystemPrompt), 0400); err != nil {
			return r, err
		}
		containerSystemPrompt = filepath.Join(privateDir, "system.md")
		roBinds = append(roBinds, localsandbox.ReadOnlyBind{
			Source: hostSystemPrompt,
			Target: containerSystemPrompt,
		})
	}
	overlayBytes, err := buildOpenCodeConfigOverlay(hostCfg, proxyAddr, req, containerSystemPrompt)
	if err != nil {
		return r, err
	}

	const containerTmp = "/.agent-workspace/tmp"
	env := []string{
		"PATH=" + proc.UserPath(),
		"HOME=" + privateDir,
		"TMPDIR=" + containerTmp,
		"XDG_CONFIG_HOME=" + xdgCfg,
		"XDG_DATA_HOME=" + xdgData,
		"XDG_CACHE_HOME=" + xdgCache,
		"XDG_STATE_HOME=" + xdgState,
		"OPENCODE_DB=" + filepath.Join(sessDir, "session.db"),
		"OPENCODE_CONFIG_CONTENT=" + string(overlayBytes),
		"OPENCODE_DISABLE_AUTOUPDATE=true",
		"OPENCODE_DISABLE_MODELS_FETCH=true",
		"OPENCODE_DISABLE_DEFAULT_PLUGINS=true",
		"DO_NOT_TRACK=1",
		"LC_ALL=C",
		"HTTP_PROXY=http://" + proxyAddr,
		"HTTPS_PROXY=http://" + proxyAddr,
		"http_proxy=http://" + proxyAddr,
		"https_proxy=http://" + proxyAddr,
		"NO_PROXY=127.0.0.1,localhost",
		"no_proxy=127.0.0.1,localhost",
	}
	if req.MCPToken != "" {
		env = append(env, "AW_OPENCODE_MCP_TOKEN="+req.MCPToken)
	}
	for _, k := range hostCfg.envVars {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	if ca := os.Getenv("NODE_EXTRA_CA_CERTS"); ca != "" {
		env = append(env, "NODE_EXTRA_CA_CERTS="+ca)
	}
	bin := binding.selection.Path
	sSpec := localsandbox.Spec{
		WorkingDir:    workDir,
		PrivateDir:    privateDir,
		ReadOnlyRoots: []string{filepath.Dir(bin)},
		WritableRoots: []string{workDir},
		ReadOnlyBinds: roBinds,
	}
	relay := localsandbox.PrivateLoopback{Socket: proxySock, Port: proxyPort, Tunnel: true}
	launch := func(args ...string) (claudeSandboxLaunch, error) {
		cmd, err := localsandbox.CommandWithPrivateLoopback(bin, args, sSpec, relay)
		if err != nil {
			return claudeSandboxLaunch{}, err
		}
		fence, err := attachPolicySandboxFence(cmd)
		if err != nil {
			return claudeSandboxLaunch{}, err
		}
		fence.env = env
		return claudeSandboxLaunch{cmd: cmd, fence: fence}, nil
	}
	if probe != nil {
		if account, err := launch("auth", "list", "--standalone", "--format", "json"); err == nil {
			defer account.fence.close()
			if body, err := runClaudeCapture(ctx, account); err == nil {
				probe.account = openCodeAccountStatus(body)
			}
		}
	}
	acpLaunch, err := launch("acp")
	if err != nil {
		return r, err
	}
	cmd, fence := acpLaunch.cmd, acpLaunch.fence
	defer fence.close()
	if probe != nil {
		init, initErr := observeLinuxOpenCodeACP(ctx, acpLaunch, binding, workDir, hostCfg, probe)
		probe.mcp = initErr == nil && init.protocolVersion == acpVersion &&
			init.name == openCodeAdapterName && init.version == selection.Version && init.httpMCP
		return r, initErr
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
	if err := fence.armAndPermit(ctx, func() error {
		p.runMu.Lock()
		defer p.runMu.Unlock()
		switch {
		case cancelRequested(execRun.cancel):
			return errAdapterCancelRequested
		case p.closed:
			return domain.Unavailable
		default:
			return ctx.Err()
		}
	}); err != nil {
		drained := fence.drained()
		_, absent, _ := w.finish(nil)
		if drained && absent {
			forgetRun()
			if errors.Is(err, errAdapterCancelRequested) {
				now := time.Now().UTC()
				r.State, r.FinishedAt = domain.RunAborted, &now
				return r, nil
			}
		} else {
			cleanRuntime = false
		}
		r.State, r.Reason = domain.RunUnknown, "OpenCode 沙箱启动身份需要对账"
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
	res, turnErr := acp.run(acpReq, mcp)
	var onFrame func(json.RawMessage) error
	if res.accepted {
		onFrame = acp.trailingFrame
	}
	exitCode, absent, frameErr := w.finish(onFrame)
	drained := fence.drained()
	absent = absent && drained
	if absent {
		forgetRun()
	} else {
		cleanRuntime = false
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
			Trust:                 domain.ProviderSandbox,
			ObservedAt:            now,
			PromptCacheKeyApplied: res.promptCacheKeyApplied,
		}
		if strings.TrimSpace(r.Text) != "" {
			r.Provider.Outcome = domain.ModelResponse
		}
	}
	return r, turnErr
}
