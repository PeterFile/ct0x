package provider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/proc"
)

const claudeDefaultBaseURL = "https://api.anthropic.com"

var claudeSemverExtract = regexp.MustCompile(`([0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?)`)

type claudeHostConfig struct {
	configDir       string
	settingsReal    string
	claudeJSONReal  string
	baseURL         string
	loopbackTarget  *url.URL
	httpsHost       string
	settingsHasAuth bool
	hasExtraBody    bool
	allowKeychain   bool
}

type claudeSandboxLaunch struct {
	cmd   *exec.Cmd
	fence *sandboxFence
}

type claudeSandboxSpec struct {
	dir     string
	workDir string

	configDir    string
	homeDir      string
	tmpDir       string
	settingsReal string
	claudeJSON   string
	mcpConfig    string

	env           []string
	args          []string
	allowKeychain bool
	binding       *executableBinding
}

func inspectClaudeHostConfig() claudeHostConfig {
	cfgDir := hostDir("CLAUDE_CONFIG_DIR", ".claude")
	home, _ := os.UserHomeDir()
	cfg := claudeHostConfig{configDir: cfgDir, baseURL: claudeDefaultBaseURL}
	var envSettings map[string]string

	if resolved, err := filepath.EvalSymlinks(filepath.Join(cfgDir, "settings.json")); err == nil {
		if info, err := os.Stat(resolved); err == nil && info.Mode().IsRegular() {
			cfg.settingsReal = resolved
			if f, err := os.Open(resolved); err == nil {
				raw, err := io.ReadAll(io.LimitReader(f, 512<<10))
				_ = f.Close()
				if err == nil {
					var doc struct {
						Env map[string]string `json:"env"`
					}
					if json.Unmarshal(raw, &doc) == nil {
						envSettings = doc.Env
					}
				}
			}
		}
	}
	if home != "" {
		if resolved, err := filepath.EvalSymlinks(filepath.Join(home, ".claude.json")); err == nil {
			if info, err := os.Stat(resolved); err == nil && info.Mode().IsRegular() {
				cfg.claudeJSONReal = resolved
			}
		}
	}
	if v := strings.TrimSpace(envSettings["ANTHROPIC_BASE_URL"]); v != "" {
		cfg.baseURL = v
	}
	if v := strings.TrimSpace(os.Getenv("ANTHROPIC_BASE_URL")); v != "" {
		cfg.baseURL = v
	}
	if envSettings["ANTHROPIC_AUTH_TOKEN"] != "" || envSettings["ANTHROPIC_API_KEY"] != "" || envSettings["CLAUDE_CODE_OAUTH_TOKEN"] != "" {
		cfg.settingsHasAuth = true
	}
	_, cfg.hasExtraBody = envSettings["CLAUDE_CODE_EXTRA_BODY"]
	hasParentToken := os.Getenv("ANTHROPIC_API_KEY") != "" || os.Getenv("ANTHROPIC_AUTH_TOKEN") != "" || os.Getenv("CLAUDE_CODE_OAUTH_TOKEN") != ""
	if !cfg.settingsHasAuth && !hasParentToken && cfg.settingsReal != "" {
		cfg.allowKeychain = true
	}
	if parsed, err := url.Parse(cfg.baseURL); err == nil {
		switch {
		case parsed.Scheme == "http" && mcpLoopback(parsed.Hostname()):
			cfg.loopbackTarget = parsed
		case parsed.Scheme == "https" && parsed.Hostname() != "":
			port := parsed.Port()
			if port == "" {
				port = "443"
			}
			cfg.httpsHost = net.JoinHostPort(strings.ToLower(parsed.Hostname()), port)
		}
	}
	return cfg
}

func (c claudeHostConfig) cacheKeyEndpoint() string {
	return strings.TrimRight(strings.ToLower(c.baseURL), "/")
}

func (c claudeHostConfig) defaultFirstParty() bool {
	return c.httpsHost == "api.anthropic.com:443" && c.loopbackTarget == nil
}

func (c claudeHostConfig) stageLinks(rtDir string) (homeDir, configDir, tmpDir string, err error) {
	homeDir = filepath.Join(rtDir, "home")
	configDir = filepath.Join(rtDir, "claude-config")
	tmpDir = filepath.Join(rtDir, "tmp")
	for _, dir := range []string{homeDir, configDir, tmpDir} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return "", "", "", err
		}
	}
	if c.settingsReal != "" {
		if err := os.Symlink(c.settingsReal, filepath.Join(configDir, "settings.json")); err != nil {
			return "", "", "", err
		}
	}
	if c.claudeJSONReal != "" {
		if err := os.Symlink(c.claudeJSONReal, filepath.Join(homeDir, ".claude.json")); err != nil {
			return "", "", "", err
		}
	}
	return homeDir, configDir, tmpDir, nil
}

func (p *claudeDriver) probeClaude(ctx context.Context, path string, binding *executableBinding, s *domain.ProviderStatus) {
	root, err := os.MkdirTemp("", "aw-claude-probe-")
	if err != nil {
		s.Evidence = "无法创建独立探测目录"
		return
	}
	defer os.RemoveAll(root)
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	work := filepath.Join(root, "work")
	if err := os.Mkdir(work, 0700); err != nil {
		s.Evidence = "无法创建独立探测目录"
		return
	}
	hostCfg := inspectClaudeHostConfig()
	homeDir, configDir, tmpDir, err := hostCfg.stageLinks(root)
	if err != nil {
		s.Evidence = "无法建立只读凭据视图"
		return
	}
	mcpCfg := filepath.Join(root, "empty-mcp.json")
	if err := os.WriteFile(mcpCfg, []byte(`{"mcpServers":{}}`), 0400); err != nil {
		s.Evidence = "无法准备只读探测配置"
		return
	}
	args := []string{
		"-p",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--verbose",
		"--strict-mcp-config",
		"--mcp-config", mcpCfg,
		"--setting-sources", "user",
	}
	env := []string{
		"PATH=" + proc.UserPath(),
		"HOME=" + homeDir,
		"TMPDIR=" + tmpDir,
		"CLAUDE_CODE_TMPDIR=" + tmpDir,
		"CLAUDE_CONFIG_DIR=" + configDir,
		"DO_NOT_TRACK=1",
		"LC_ALL=C",
	}
	for _, k := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	launch, err := buildClaudeSandboxCommand(claudeSandboxSpec{
		dir:           root,
		workDir:       work,
		configDir:     configDir,
		homeDir:       homeDir,
		tmpDir:        tmpDir,
		settingsReal:  hostCfg.settingsReal,
		claudeJSON:    hostCfg.claudeJSONReal,
		mcpConfig:     mcpCfg,
		env:           env,
		args:          args,
		allowKeychain: hostCfg.allowKeychain,
		binding:       binding,
	})
	if err != nil {
		s.Evidence = "无法构造受限的 Claude Code 探测沙箱"
		return
	}
	defer launch.fence.close()
	w, err := startWire(ctx, launch.cmd, binding.launchGate(nil))
	if err != nil {
		s.Evidence = "无法启动只读协议探测"
		return
	}
	if err := launch.fence.armAndPermit(ctx, nil); err != nil {
		launch.fence.drained()
		_, _, _ = w.finish(nil)
		s.Evidence = "无法确认 Claude Code 探测沙箱身份"
		return
	}
	conn := claudeConnection{w: w, cancel: ctx.Done()}
	info, initErr := conn.initialize()
	exit, absent, _ := w.finish(nil)
	drained := launch.fence.drained()
	if initErr != nil || exit != 0 || !absent || !drained {
		s.Evidence = "Claude Code 未返回有效握手"
		return
	}
	if s.Version == "" && info.Version != "" {
		if match := claudeSemverExtract.FindString(info.Version); match != "" {
			s.Version = match
		}
	}
	if s.Version == "" {
		s.Version = probeClaudeVersionOffline(ctx, root, work, configDir, homeDir, tmpDir, hostCfg, binding)
	}
	s.Install = domain.InstallPresent
	s.MCPToolRoute = true
	s.Models = info.Models
	s.Evidence = "Claude Code stream-json 已握手，模型服务未探测"
	env = append(env, "ANTHROPIC_BASE_URL="+hostCfg.baseURL)
	s.Account = probeClaudeAuthStatus(ctx, root, work, configDir, homeDir, tmpDir, hostCfg, binding, env)
	switch s.Account {
	case domain.AccountLoggedIn:
		s.Evidence = "Claude Code stream-json 已握手，原生账户检查通过，模型服务未探测"
	case domain.AccountLoggedOut:
		s.Evidence = "Claude Code stream-json 已握手，宿主机未登录"
	}
}

func probeClaudeVersionOffline(ctx context.Context, root, work, configDir, homeDir, tmpDir string, hostCfg claudeHostConfig, binding *executableBinding) string {
	dir := filepath.Join(root, "ver")
	if err := os.Mkdir(dir, 0700); err != nil {
		return ""
	}
	launch, err := buildClaudeSandboxCommand(claudeSandboxSpec{
		dir:          dir,
		workDir:      work,
		configDir:    configDir,
		homeDir:      homeDir,
		tmpDir:       tmpDir,
		settingsReal: hostCfg.settingsReal,
		claudeJSON:   hostCfg.claudeJSONReal,
		env:          []string{"PATH=" + proc.UserPath(), "HOME=" + homeDir, "TMPDIR=" + tmpDir, "CLAUDE_CONFIG_DIR=" + configDir, "LC_ALL=C"},
		args:         []string{"--version"},
		binding:      binding,
	})
	if err != nil {
		return ""
	}
	defer launch.fence.close()
	out, runErr := runClaudeCapture(ctx, launch)
	if runErr == nil {
		return claudeSemverExtract.FindString(string(out))
	}
	return ""
}

func probeClaudeAuthStatus(ctx context.Context, root, work, configDir, homeDir, tmpDir string, hostCfg claudeHostConfig, binding *executableBinding, env []string) domain.AccountState {
	dir := filepath.Join(root, "auth")
	if err := os.Mkdir(dir, 0700); err != nil {
		return domain.AccountUnknown
	}
	launch, err := buildClaudeSandboxCommand(claudeSandboxSpec{
		dir:           dir,
		workDir:       work,
		configDir:     configDir,
		homeDir:       homeDir,
		tmpDir:        tmpDir,
		settingsReal:  hostCfg.settingsReal,
		claudeJSON:    hostCfg.claudeJSONReal,
		env:           env,
		args:          []string{"auth", "status"},
		allowKeychain: hostCfg.allowKeychain,
		binding:       binding,
	})
	if err != nil {
		return domain.AccountUnknown
	}
	defer launch.fence.close()
	out, captureErr := runClaudeCapture(ctx, launch)
	var parsed struct {
		LoggedIn *bool `json:"loggedIn"`
	}
	if json.Unmarshal(out, &parsed) == nil && parsed.LoggedIn != nil {
		if *parsed.LoggedIn && captureErr == nil {
			return domain.AccountLoggedIn
		}
		var status *exec.ExitError
		if !*parsed.LoggedIn && (captureErr == nil || errors.As(captureErr, &status) && status.ExitCode() == 1) {
			return domain.AccountLoggedOut
		}
	}
	return domain.AccountUnknown
}

func runClaudeCapture(ctx context.Context, launch claudeSandboxLaunch) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stdout, err := launch.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if launch.cmd.SysProcAttr == nil {
		launch.cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	launch.cmd.SysProcAttr.Setpgid = true
	if err := launch.cmd.Start(); err != nil {
		_ = stdout.Close()
		return nil, err
	}
	cancel := context.AfterFunc(ctx, func() {
		_ = stdout.Close()
		_ = syscall.Kill(-launch.cmd.Process.Pid, syscall.SIGKILL)
		_ = launch.cmd.Process.Kill()
	})
	defer cancel()
	if err := launch.fence.armAndPermit(ctx, nil); err != nil {
		launch.fence.close()
		_ = syscall.Kill(-launch.cmd.Process.Pid, syscall.SIGKILL)
		_ = launch.cmd.Process.Kill()
		_ = stdout.Close()
		_ = launch.cmd.Wait()
		return nil, err
	}
	const outputLimit = 256 << 10
	data, readErr := io.ReadAll(io.LimitReader(stdout, outputLimit))
	_ = stdout.Close()
	waitErr := launch.cmd.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !launch.fence.drained() || len(data) == outputLimit {
		return nil, protocolError
	}
	if waitErr != nil {
		return data, waitErr
	}
	return data, readErr
}

func (p *claudeDriver) isClaudeCacheKeyRejected(endpoint string) bool {
	p.claudeCacheMu.Lock()
	defer p.claudeCacheMu.Unlock()
	return p.claudeCacheKeyRejected[endpoint]
}

func (p *claudeDriver) markClaudeCacheKeyRejected(endpoint string) {
	p.claudeCacheMu.Lock()
	defer p.claudeCacheMu.Unlock()
	if p.claudeCacheKeyRejected == nil {
		p.claudeCacheKeyRejected = make(map[string]bool)
	}
	p.claudeCacheKeyRejected[endpoint] = true
}

func (p *claudeDriver) executeCLI(ctx context.Context, selection domain.ProviderSelection, binding *executableBinding, req domain.RunRequest, event func(domain.ProviderEvent) error, compact bool) (domain.ExecutionReceipt, error) {
	r := domain.ExecutionReceipt{State: domain.RunNotStarted}
	if compact {
		r.Reason = "Claude Code 不支持独立会话压缩"
		return r, domain.Unavailable
	}
	if req.ClaimToken == "" || !filepath.IsAbs(req.CWD) || (req.NetworkMode != "" && !req.NetworkMode.Valid()) {
		return r, domain.Invalid
	}
	if binding == nil || binding.check() != nil {
		return r, *executableChanged
	}
	if req.AccountID != "" {
		receipt, _, err := p.runClaudeOnce(ctx, selection, binding, req, event, false)
		return receipt, err
	}
	hostCfg := inspectClaudeHostConfig()
	endpointKey := hostCfg.cacheKeyEndpoint()
	_, hasExtraBody := os.LookupEnv("CLAUDE_CODE_EXTRA_BODY")
	wantCacheKey := req.PromptCacheKey != "" && !hasExtraBody && !hostCfg.hasExtraBody && !hostCfg.defaultFirstParty() && !p.isClaudeCacheKeyRejected(endpointKey)
	receipt, retryNoCache, err := p.runClaudeOnce(ctx, selection, binding, req, event, wantCacheKey)
	if retryNoCache {
		p.markClaudeCacheKeyRejected(endpointKey)
		retryReq := req
		retryReq.NativeSessionID = ""
		receipt, _, err = p.runClaudeOnce(ctx, selection, binding, retryReq, event, false)
	}
	return receipt, err
}

func (p *claudeDriver) prepareClaude(turn *sessionTurn[struct{}], req domain.RunRequest, source, workDir string) (*exec.Cmd, error) {
	rtDir, err := os.MkdirTemp(p.runtimeDir, "claude-")
	if err != nil {
		return nil, err
	}
	if resolved, err := filepath.EvalSymlinks(rtDir); err == nil {
		rtDir = resolved
	}
	turn.dir = rtDir
	mcpCfgPath := filepath.Join(rtDir, "mcp.json")
	mcpMap := map[string]any{}

	if req.MCPURL != "" {
		mcpMap[domain.MemberMCPName] = map[string]any{
			"type":    "http",
			"url":     req.MCPURL,
			"headers": map[string]string{"Authorization": "Bearer " + req.MCPToken},
		}
	}
	mcpBytes, err := json.Marshal(map[string]any{"mcpServers": mcpMap})
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(mcpCfgPath, mcpBytes, 0400); err != nil {
		return nil, err
	}
	args := []string{
		"-p",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--include-partial-messages",
		"--verbose",
		"--mcp-config", mcpCfgPath,
		"--permission-prompt-tool", "stdio",
	}
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}
	if req.ThinkingLevel != "" {
		if !levelID.MatchString(req.ThinkingLevel) {
			return nil, domain.Invalid
		}
		args = append(args, "--effort", req.ThinkingLevel)
	}
	if req.NativeSessionID != "" {
		args = append(args, "--resume", req.NativeSessionID)
	}
	var systemPromptPath string
	if req.SystemPrompt != "" {
		systemPromptPath = filepath.Join(rtDir, "system.md")
		if err := os.WriteFile(systemPromptPath, []byte(req.SystemPrompt), 0400); err != nil {
			return nil, err
		}
		args = append(args, "--append-system-prompt-file", systemPromptPath)
	}
	if req.AccountID != "" {
		args = append(args, "--setting-sources", "user")
	}
	cmd := exec.Command(turn.scope.binary.Path, args...)
	cmd.Dir = workDir
	if req.AccountID != "" {
		cmd.Env = namedClaudeEnvironment(req.AccountHome)
	} else {
		cmd.Env = append(cmd.Environ(), "PATH="+proc.UserPath())
	}
	if req.PromptCacheKey != "" {
		extra, err := json.Marshal(map[string]string{"prompt_cache_key": req.PromptCacheKey})
		if err != nil {
			return nil, err
		}
		cmd.Env = append(cmd.Env, "CLAUDE_CODE_EXTRA_BODY="+string(extra))
	}
	cmd.Env = cleanProcessEnv(cmd.Env, workDir)
	if req.Boundary != nil {
		session, err := adapterSessionDirectory(p.runtimeDir, req.ProviderID, req)
		if err != nil {
			return nil, err
		}
		profile := filepath.Join(rtDir, "profile")
		if err := os.Mkdir(profile, 0700); err != nil {
			return nil, err
		}
		links := []string{"settings.json", "CLAUDE.md", ".credentials.json", ".claude.json", "commands", "agents", "rules", "skills", "plugins", "hooks", "output-styles"}
		if err := linkProfileFiles(source, profile, links...); err != nil {
			return nil, err
		}
		if err := os.Symlink(session, filepath.Join(profile, "projects")); err != nil {
			return nil, err
		}
		roRoots := profileReadRoots(source, links...)
		if req.AccountID == "" {
			if file := inspectClaudeHostConfig().claudeJSONReal; file != "" {
				roRoots = append(roRoots, file)
			}
		} else {
			cmd.Env = setEnvValue(cmd.Env, "HOME", profile)
		}
		cmd.Env = setEnvValue(cmd.Env, "CLAUDE_CONFIG_DIR", profile)
		rwRoots := []string{rtDir, workDir, session}
		res, wrapErr := wrapBoundaryCommand(cmd, req.Boundary, boundaryLaunch{
			PolicyDir:       rtDir,
			ExecutableFiles: turn.scope.binding.files,
			ReadOnlyRoots:   roRoots,
			WritableRoots:   rwRoots,
		})
		if wrapErr != nil {
			return nil, wrapErr
		}
		turn.boundary = res
	}
	return cmd, nil
}

func (p *claudeDriver) runClaudeOnce(ctx context.Context, selection domain.ProviderSelection, binding *executableBinding, req domain.RunRequest, event func(domain.ProviderEvent) error, useCacheKey bool) (r domain.ExecutionReceipt, retry bool, err error) {
	r.State = domain.RunNotStarted
	workDir, err := filepath.EvalSymlinks(req.CWD)
	if err != nil {
		return r, false, domain.Unavailable
	}
	source := req.AccountHome
	if source == "" {
		source = hostDir("CLAUDE_CONFIG_DIR", ".claude")
	}
	if !useCacheKey {
		req.PromptCacheKey = ""
	}
	turn, err := p.acquire(ctx, selection, binding, req, event, false,
		filepath.Join(source, "settings.json"), filepath.Join(source, ".credentials.json"), filepath.Join(source, ".claude.json"),
		filepath.Join(source, "CLAUDE.md"), filepath.Join(workDir, "CLAUDE.md"), filepath.Join(workDir, ".claude", "CLAUDE.md"),
		filepath.Join(workDir, ".claude", "settings.json"), filepath.Join(workDir, ".claude", "settings.local.json"), filepath.Join(workDir, ".mcp.json"))
	if err != nil {
		return r, false, err
	}
	defer turn.finish(&r, &err)
	var cmd *exec.Cmd
	if !turn.warm {
		cmd, err = p.prepareClaude(turn, req, source, workDir)
		if err != nil {
			return r, false, err
		}
	}
	if err = turn.open(cmd, scanWireFrames, &r); err != nil {
		if errors.Is(err, errAdapterCancelRequested) {
			now := time.Now().UTC()
			r.State, r.FinishedAt = domain.RunAborted, &now
			return r, false, nil
		}
		if r.Process.PID == 0 {
			return r, false, domain.Problem{Code: domain.Unavailable, Message: "无法启动 Claude Code 或确认其进程身份"}
		}
		return r, false, err
	}
	hasClaim := func(value string) bool { return req.ClaimToken != "" && strings.Contains(value, req.ClaimToken) }
	activity := activitySink{token: req.MCPToken, cwd: workDir, event: event}
	conn := claudeConnection{
		w:        turn.wire,
		cancel:   turn.claim.cancel,
		activity: &activity,
		hasClaim: hasClaim,
		accept: func(sessionID string) error {
			if sessionID != "" && nativeID.MatchString(sessionID) && !hasClaim(sessionID) {
				r.NativeSessionID = sessionID
			}
			return acknowledge(&r, event)
		},
	}
	if turn.warm {
		conn.sessionID = req.NativeSessionID
	} else if _, err := conn.initialize(); err != nil {
		_, absent, _ := turn.drain(nil)
		if !absent {
			r.WriteEvidence = domain.WriteInputNotSent
			r.State, r.Reason = domain.RunUnknown, "Claude Code 初始化中断，等待对账"
			return r, false, err
		}
		if errors.Is(err, errAdapterCancelRequested) {
			now := time.Now().UTC()
			r.State, r.FinishedAt = domain.RunAborted, &now
			return r, false, nil
		}
		r.Reason = "Claude Code 初始化失败"
		return r, false, err
	}
	res, turnErr := conn.runTurn(req)
	keep := res.initialized && r.NativeSessionID != "" &&
		conn.sessionID == r.NativeSessionID && (req.NativeSessionID == "" || req.NativeSessionID == r.NativeSessionID) && turn.parkStream(res.adapterResult, &activity, turnErr)
	if !keep {
		exitCode, absent, _ := turn.drain(nil)
		if ctx.Err() != nil {
			r.State, r.Reason = domain.RunUnknown, "Claude Code 执行超时或上下文取消，等待对账"
			return r, false, ctx.Err()
		}
		if useCacheKey && res.promptCacheRejected && absent && !turn.warm {
			return r, true, nil
		}
		if res.cancelledBySignal && absent {
			now := time.Now().UTC()
			r.State, r.FinishedAt = domain.RunAborted, &now
			return r, false, nil
		}
		validExit := res.state != "" && ((res.state == domain.RunSucceeded && exitCode == 0) || (res.state == domain.RunFailed && (exitCode == 0 || exitCode == 1)))
		if turnErr != nil || !absent || activity.err != nil || !validExit {
			r.State, r.Reason = domain.RunUnknown, "Claude Code 未返回可核验的终态，需对账"
			if activity.err != nil {
				return r, false, activity.err
			}
			if turnErr != nil {
				return r, false, turnErr
			}
			return r, false, protocolError
		}
	}
	r.State, r.Text, r.Reason = res.state, res.text, res.reason
	r.Provider = res.failure
	r.Usage, r.ContextWindow = res.usage, res.contextWindow
	r.UsageCalls, r.Accounting = res.calls, res.accounting
	if len(res.calls) > 0 {
		r.FirstCallUsage = claudeUsage(res.calls[0].UsageTokens)
	}
	if r.NativeSessionID == "" && conn.sessionID != "" && nativeID.MatchString(conn.sessionID) && !hasClaim(conn.sessionID) {
		r.NativeSessionID = conn.sessionID
	}
	now := time.Now().UTC()
	r.FinishedAt = &now
	if r.State == domain.RunSucceeded && selection.Bound() {
		applied := useCacheKey && req.PromptCacheKey != ""
		r.Provider = &domain.ProviderRunEvidence{
			Selection:             selection,
			Trust:                 domain.TrustedLocal,
			ObservedAt:            now,
			PromptCacheKeyApplied: &applied,
		}
		if strings.TrimSpace(r.Text) != "" {
			r.Provider.Outcome = domain.ModelResponse
		}
	}
	if req.MCPToken != "" {
		r.Text = strings.ReplaceAll(r.Text, req.MCPToken, "[已脱敏]")
	}
	return r, false, nil
}
