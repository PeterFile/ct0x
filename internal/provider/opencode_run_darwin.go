package provider

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/proc"
)

func probeOpenCodeVersionOffline(ctx context.Context, _ string, binding *executableBinding) string {
	if !offlineSandboxAvailable() || binding == nil || len(binding.files) == 0 {
		return ""
	}
	dir, err := os.MkdirTemp("", "aw-oc-ver-")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(dir)
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	homeDir := filepath.Join(dir, "home")
	tmpDir := filepath.Join(dir, "tmp")
	for _, sub := range []string{homeDir, tmpDir} {
		if err := os.Mkdir(sub, 0700); err != nil {
			return ""
		}
	}
	bin := binding.selection.Path
	var readFiles []string
	for _, f := range binding.files {
		readFiles = append(readFiles, f.path)
	}
	policyPath := filepath.Join(dir, "ver.sb")
	profile := darwinNativeProfile{
		readTrees:   []string{dir, homeDir, tmpDir, filepath.Dir(bin)},
		readFiles:   readFiles,
		writeTrees:  []string{homeDir, tmpDir},
		denyWrites:  []string{policyPath, bin},
		cfprefsRead: true,
	}
	cmd, err := profile.sandboxedCommand(policyPath, bin, dir, []string{
		"PATH=" + proc.UserPath(),
		"HOME=" + homeDir,
		"TMPDIR=" + tmpDir,
		"XDG_CONFIG_HOME=" + homeDir,
		"XDG_DATA_HOME=" + homeDir,
		"XDG_CACHE_HOME=" + homeDir,
		"XDG_STATE_HOME=" + homeDir,
		"OPENCODE_DISABLE_AUTOUPDATE=true",
		"OPENCODE_DISABLE_MODELS_FETCH=true",
		"DO_NOT_TRACK=1",
		"LC_ALL=C",
	}, []string{"--version"})
	if err != nil {
		return ""
	}
	var out boundedLoginResult
	cmd.Stdout = &out
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil && len(out.text.Bytes()) == 0 {
		return ""
	}
	return openCodeVersionExtract.FindString(out.text.String())
}

func reserveLoopbackPort() (int, error) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	return port, nil
}

func (p *Provider) runOpenCodePlatform(ctx context.Context, selection domain.ProviderSelection, binding *executableBinding, hostCfg openCodeHostConfig, req domain.RunRequest, event func(domain.ProviderEvent) error, probe *openCodeProbe) (domain.ExecutionReceipt, error) {
	r := domain.ExecutionReceipt{State: domain.RunNotStarted}
	if !offlineSandboxAvailable() {
		return r, domain.Problem{Code: domain.Unavailable, Message: "找不到 macOS Seatbelt 启动器"}
	}
	workDir, err := filepath.EvalSymlinks(req.CWD)
	if err != nil {
		return r, domain.Unavailable
	}
	runtimeRoot := p.runtimeDir
	if probe != nil {
		runtimeRoot = workDir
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
	homeDir := filepath.Join(rtDir, "home")
	tmpDir := filepath.Join(rtDir, "tmp")
	xdgCfg := filepath.Join(rtDir, "xdg_cfg")
	xdgData := filepath.Join(rtDir, "xdg_data")
	xdgCache := filepath.Join(rtDir, "xdg_cache")
	xdgState := filepath.Join(rtDir, "xdg_state")
	sessDir := filepath.Join(rtDir, "sess")
	clientHome := filepath.Join(rtDir, "client-home")
	clientTmp := filepath.Join(rtDir, "client-tmp")
	for _, sub := range []string{
		homeDir, tmpDir,
		filepath.Join(xdgCfg, "opencode"),
		filepath.Join(xdgData, "opencode"),
		xdgCache, xdgState, sessDir, clientHome, clientTmp,
	} {
		if err := os.MkdirAll(sub, 0700); err != nil {
			return r, err
		}
	}
	var denyWrites, readFiles []string
	for _, f := range binding.files {
		readFiles = append(readFiles, f.path)
		denyWrites = append(denyWrites, f.path)
	}
	if hostCfg.authJSONReal != "" {
		link := filepath.Join(xdgData, "opencode", "auth.json")
		if err := os.Symlink(hostCfg.authJSONReal, link); err != nil {
			return r, err
		}
		readFiles = append(readFiles, hostCfg.authJSONReal)
		denyWrites = append(denyWrites, hostCfg.authJSONReal, link)
	}
	if hostCfg.configJSONReal != "" {
		link := filepath.Join(xdgCfg, "opencode", "opencode.json")
		if err := os.Symlink(hostCfg.configJSONReal, link); err != nil {
			return r, err
		}
		readFiles = append(readFiles, hostCfg.configJSONReal)
		denyWrites = append(denyWrites, hostCfg.configJSONReal, link)
	}
	var systemPromptPath string
	if req.SystemPrompt != "" {
		systemPromptPath = filepath.Join(rtDir, "system.md")
		if err := os.WriteFile(systemPromptPath, []byte(req.SystemPrompt), 0400); err != nil {
			return r, err
		}
		readFiles = append(readFiles, systemPromptPath)
		denyWrites = append(denyWrites, systemPromptPath)
	}

	proxyCfg := adapterProxyConfig{
		modelHTTPSHosts:     hostCfg.httpsHosts,
		modelLoopbackTarget: hostCfg.loopbackTarget,
		allowPublicEgress:   req.NetworkMode == domain.NetworkPublicEgress,
	}
	if probe != nil {
		proxyCfg = adapterProxyConfig{}
	}
	if req.MCPURL != "" {
		proxyCfg.mcpURL = req.MCPURL
		proxyCfg.mcpToken = req.MCPToken
	}
	proxy, proxyAddr, err := startDarwinAdapterProxy(ctx, proxyCfg)
	if err != nil {
		return r, err
	}
	defer func() { _ = proxy.Close() }()

	overlayBytes, err := buildOpenCodeConfigOverlay(hostCfg, proxyAddr, req, systemPromptPath)
	if err != nil {
		return r, err
	}
	servePort, err := reserveLoopbackPort()
	if err != nil {
		return r, err
	}
	portStr := strconv.Itoa(servePort)
	serveAddr := "127.0.0.1:" + portStr
	password := rand.Text()
	bin := binding.selection.Path

	servePolicy := filepath.Join(rtDir, "serve.sb")
	denyWrites = append(denyWrites, servePolicy)
	serveEnv := []string{
		"PATH=" + proc.UserPath(),
		"HOME=" + homeDir,
		"TMPDIR=" + tmpDir,
		"XDG_CONFIG_HOME=" + xdgCfg,
		"XDG_DATA_HOME=" + xdgData,
		"XDG_CACHE_HOME=" + xdgCache,
		"XDG_STATE_HOME=" + xdgState,
		"OPENCODE_DB=" + filepath.Join(sessDir, "session.db"),
		"OPENCODE_PASSWORD=" + password,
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
		serveEnv = append(serveEnv, "AW_OPENCODE_MCP_TOKEN="+req.MCPToken)
	}
	for _, k := range hostCfg.envVars {
		if v := os.Getenv(k); v != "" {
			serveEnv = append(serveEnv, k+"="+v)
		}
	}
	if ca := os.Getenv("NODE_EXTRA_CA_CERTS"); ca != "" {
		serveEnv = append(serveEnv, "NODE_EXTRA_CA_CERTS="+ca)
	}

	serveProfile := darwinNativeProfile{
		readTrees:    []string{rtDir, homeDir, tmpDir, workDir, xdgCfg, xdgData, xdgCache, xdgState, sessDir, filepath.Dir(bin)},
		readFiles:    readFiles,
		writeTrees:   []string{homeDir, tmpDir, workDir, xdgCfg, xdgData, xdgCache, xdgState, sessDir},
		denyWrites:   denyWrites,
		loopbackBind: []string{serveAddr},
		loopback:     []string{proxyAddr},
		cfprefsRead:  true,
	}
	serveCmd, err := serveProfile.sandboxedCommand(servePolicy, bin, workDir, serveEnv, []string{
		"--print-logs", "serve", "--stdio", "--hostname", "127.0.0.1", "--port", portStr,
	})
	if err != nil {
		return r, err
	}

	execRun := &adapterExecution{claim: sha256.Sum256([]byte(req.ClaimToken)), cancel: make(chan struct{})}
	serveWire, err := startWire(ctx, serveCmd, binding.launchGate(func(e domain.ProviderEvent) error {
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
			return r, domain.Problem{Code: domain.Unavailable, Message: "无法启动 OpenCode 服务或确认其进程身份"}
		}
		return r, err
	}
	serveStopped := false
	stopServe := func() bool {
		if serveStopped {
			return true
		}
		_ = stopOpenCodeProcessGroup(serveWire)
		_, absent, _ := serveWire.finish(nil)
		serveStopped = absent
		return absent
	}
	defer func() {
		if !serveStopped {
			_ = stopServe()
		}
	}()

	readyStop := make(chan struct{})
	readyDone := make(chan struct{})
	defer close(readyDone)
	var readyOnce sync.Once
	closeReadyStop := func() { readyOnce.Do(func() { close(readyStop) }) }
	readyTimer := time.AfterFunc(15*time.Second, closeReadyStop)
	defer readyTimer.Stop()
	go func() {
		select {
		case <-execRun.cancel:
			closeReadyStop()
		case <-readyDone:
		}
	}()
	expectedURL := "http://" + serveAddr
	serveReady := false
waitServe:
	for !serveReady {
		raw, nextErr := serveWire.next(readyStop)
		if errors.Is(nextErr, errAdapterCancelRequested) {
			absent := stopServe()
			if cancelRequested(execRun.cancel) {
				if absent {
					forgetRun()
					now := time.Now().UTC()
					r.State, r.FinishedAt = domain.RunAborted, &now
					return r, nil
				}
				cleanRuntime = false
				r.State, r.Reason = domain.RunUnknown, "OpenCode 服务退出状态未证实，需对账"
				return r, errAdapterCancelRequested
			}
			if absent {
				forgetRun()
				r.Reason = "OpenCode 服务未在预期时间内就绪"
				return r, domain.Unavailable
			}
			cleanRuntime = false
			r.State, r.Reason = domain.RunUnknown, "OpenCode 服务退出状态未证实，需对账"
			return r, domain.Unavailable
		}
		if nextErr != nil {
			absent := stopServe()
			if absent {
				forgetRun()
				if errorsIsCanceled(ctx.Err()) {
					r.State, r.Reason = domain.RunUnknown, "OpenCode 服务启动超时或被取消"
					return r, ctx.Err()
				}
				return r, domain.Problem{Code: domain.Unavailable, Message: "OpenCode 服务未能成功监听端口"}
			}
			cleanRuntime = false
			r.State, r.Reason = domain.RunUnknown, "OpenCode 服务退出状态未证实，需对账"
			return r, nextErr
		}
		var readyMsg struct {
			URL string `json:"url"`
		}
		if json.Unmarshal(raw, &readyMsg) == nil && readyMsg.URL == expectedURL {
			serveReady = true
			break waitServe
		}
	}

	if err := verifyOpenCodeServerOwnership(ctx, serveWire.identity.PID, servePort, password); err != nil {
		absent := stopServe()
		if absent {
			forgetRun()
			return r, err
		}
		cleanRuntime = false
		r.State, r.Reason = domain.RunUnknown, "OpenCode 服务身份校验失败后退出未证实，需对账"
		return r, err
	}

	clientPolicy := filepath.Join(rtDir, "client.sb")
	clientDenyWrites := append(append([]string(nil), denyWrites...), clientPolicy)
	clientProfile := darwinNativeProfile{
		readTrees:   []string{rtDir, clientHome, clientTmp, workDir, xdgCfg, xdgData, filepath.Dir(bin)},
		readFiles:   readFiles,
		writeTrees:  []string{clientHome, clientTmp, xdgCfg, xdgData, xdgCache, xdgState},
		denyWrites:  clientDenyWrites,
		loopback:    []string{serveAddr},
		cfprefsRead: true,
	}
	clientArgs := []string{
		"--print-logs", "run",
		"--server", expectedURL,
		"--format", "json",
		"--auto",
	}
	effectiveModel := req.Model
	if effectiveModel != "" {
		clientArgs = append(clientArgs, "--model", effectiveModel)
	} else {
		effectiveModel = hostCfg.defaultModel
	}
	if req.NativeSessionID != "" {
		clientArgs = append(clientArgs, "--session", req.NativeSessionID)
	}
	clientArgs = append(clientArgs, "--", req.Prompt)

	clientEnv := []string{
		"PATH=" + proc.UserPath(),
		"HOME=" + clientHome,
		"TMPDIR=" + clientTmp,
		"XDG_CONFIG_HOME=" + xdgCfg,
		"XDG_DATA_HOME=" + xdgData,
		"XDG_CACHE_HOME=" + xdgCache,
		"XDG_STATE_HOME=" + xdgState,
		"OPENCODE_PASSWORD=" + password,
		"OPENCODE_DISABLE_AUTOUPDATE=true",
		"OPENCODE_DISABLE_MODELS_FETCH=true",
		"OPENCODE_DISABLE_DEFAULT_PLUGINS=true",
		"DO_NOT_TRACK=1",
		"LC_ALL=C",
		"NO_PROXY=127.0.0.1,localhost",
	}
	if probe != nil {
		var probeErr error
		commands := [][]string{
			{"auth", "list", "--format", "json", "--server", expectedURL},
			{"mcp", "list", "--server", expectedURL},
		}
		if hostCfg.usesConfiguredModel() {
			commands = append(commands, []string{"models", "--server", expectedURL})
		}
		for _, args := range commands {
			if ctx.Err() != nil {
				probeErr = ctx.Err()
				break
			}
			policy := filepath.Join(rtDir, "probe-"+args[0]+".sb")
			profile := clientProfile
			profile.denyWrites = append(append([]string(nil), clientProfile.denyWrites...), policy)
			cmd, err := profile.sandboxedCommand(policy, bin, workDir, clientEnv, args)
			if err != nil {
				probeErr = err
				break
			}
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				probeErr = err
				break
			}
			if err := cmd.Start(); err != nil {
				_ = stdout.Close()
				probeErr = err
				break
			}
			cancel := context.AfterFunc(ctx, func() { _ = cmd.Process.Kill() })
			const outputLimit = 256 << 10
			output, readErr := io.ReadAll(io.LimitReader(stdout, outputLimit))
			_ = stdout.Close()
			probeErr = errors.Join(readErr, cmd.Wait())
			cancel()
			if probeErr != nil {
				break
			}
			if len(output) == outputLimit {
				probeErr = protocolError
				break
			}
			switch args[0] {
			case "auth":
				probe.account = openCodeAccountStatus(output)
			case "mcp":
				probe.mcp = observedOpenCodeMCPList(output)
			case "models":
				if probe.account != domain.AccountLoggedIn && hostCfg.confirmsConfiguredModel(output) {
					probe.account = domain.AccountNotRequired
				}
			}
		}
		if !stopServe() {
			cleanRuntime = false
			r.State, r.Reason = domain.RunUnknown, "OpenCode 探测服务退出状态未证实，需对账"
			return r, domain.Unavailable
		}
		forgetRun()
		return r, probeErr
	}
	clientCmd, err := clientProfile.sandboxedCommand(clientPolicy, bin, workDir, clientEnv, clientArgs)
	if err != nil {
		if stopServe() {
			forgetRun()
		} else {
			cleanRuntime = false
		}
		return r, err
	}
	clientWire, err := startWire(ctx, clientCmd, binding.launchGate(nil))
	if err != nil {
		if stopServe() {
			forgetRun()
		} else {
			cleanRuntime = false
		}
		return r, err
	}
	_ = clientWire.input.Close()

	hasClaim := func(value string) bool { return req.ClaimToken != "" && strings.Contains(value, req.ClaimToken) }
	activity := activitySink{token: req.MCPToken, cwd: workDir, event: func(e domain.ProviderEvent) error {
		if event == nil {
			return nil
		}
		e.Selection = selection
		return event(e)
	}}
	acc := openCodeEventAccumulator{
		hasClaim:      hasClaim,
		activity:      &activity,
		generation:    req.ContextGeneration,
		defaultModel:  effectiveModel,
		contextLimits: hostCfg.modelContextLimits,
		accept: func(sessionID string) error {
			if sessionID != "" && nativeID.MatchString(sessionID) && !hasClaim(sessionID) {
				r.NativeSessionID = sessionID
			}
			return acknowledge(&r, event)
		},
	}

	cancel := execRun.cancel
	signalled := false
	var streamErr error
	for {
		raw, nextErr := clientWire.next(cancel)
		if errors.Is(nextErr, errAdapterCancelRequested) {
			cancel = nil
			signalled = true
			_ = signalIdentity(clientWire.identity)
			_ = stopOpenCodeProcessGroup(serveWire)
			continue
		}
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			streamErr = nextErr
			break
		}
		if err := acc.apply(raw); err != nil {
			streamErr = err
			break
		}
	}

	clientExit, clientAbsent, _ := clientWire.finish(nil)
	serveAbsent := stopServe()
	absent := clientAbsent && serveAbsent
	if absent {
		forgetRun()
	} else {
		cleanRuntime = false
	}
	if ctx.Err() != nil {
		r.State, r.Reason = domain.RunUnknown, "OpenCode 执行超时或上下文取消，等待对账"
		return r, ctx.Err()
	}
	if signalled && absent {
		now := time.Now().UTC()
		r.State, r.FinishedAt = domain.RunAborted, &now
		return r, nil
	}
	if activity.err != nil {
		r.State, r.Reason = domain.RunUnknown, "OpenCode 活动回执失败，需对账"
		return r, activity.err
	}
	if !absent {
		r.State, r.Reason = domain.RunUnknown, "OpenCode 进程组退出未获证实，需对账"
		return r, protocolError
	}
	if acc.sessionID != "" && r.NativeSessionID == "" && !hasClaim(acc.sessionID) {
		r.NativeSessionID = acc.sessionID
	}
	if streamErr != nil || (acc.failReason != "" && clientExit == 0) {
		if acc.failReason != "" {
			r.State = domain.RunFailed
			r.Reason = acc.failReason
			now := time.Now().UTC()
			r.FinishedAt = &now
			return r, nil
		}
		r.State, r.Reason = domain.RunUnknown, "OpenCode 未返回可核验的终态，需对账"
		return r, streamErr
	}
	if acc.failReason != "" || clientExit != 0 {
		r.State = domain.RunFailed
		if acc.failReason != "" {
			r.Reason = acc.failReason
		} else {
			r.Reason = "OpenCode 返回非零退出状态"
		}
		now := time.Now().UTC()
		r.FinishedAt = &now
		return r, nil
	}
	if !acc.finishedStop && acc.text.Len() == 0 {
		r.State, r.Reason = domain.RunUnknown, "OpenCode 未返回完整回合终态，需对账"
		return r, protocolError
	}
	if !acc.accepted {
		if err := acc.acceptSession(acc.sessionID); err != nil {
			r.State, r.Reason = domain.RunUnknown, "OpenCode 会话确认失败，需对账"
			return r, err
		}
	}
	r.State = domain.RunSucceeded
	r.Text = acc.text.String()
	if req.MCPToken != "" {
		r.Text = strings.ReplaceAll(r.Text, req.MCPToken, "[已脱敏]")
	}
	r.Usage = acc.usage
	r.ContextWindow = acc.contextWindow
	now := time.Now().UTC()
	r.FinishedAt = &now
	if selection.Bound() {
		r.Provider = &domain.ProviderRunEvidence{
			Selection:  selection,
			Trust:      domain.ProviderSandbox,
			ObservedAt: now,
		}
		if strings.TrimSpace(r.Text) != "" {
			r.Provider.Outcome = domain.ModelResponse
		}
	}
	return r, nil
}

func observedOpenCodeMCPList(output []byte) bool {
	text := strings.TrimSpace(string(output))
	if text == "No MCP servers configured" {
		return true
	}
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 || !strings.Contains("✓⚠✗○", fields[0]) {
			return false
		}
	}
	return true
}
