package provider

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

const openCodeDBCoupledMessage = "OpenCode 宿主机凭据与可写 opencode.db 耦合，受上游限制无法零复制隔离；请改用 auth.json、opencode.json 或环境变量凭据"

var openCodeVersionExtract = regexp.MustCompile(`([0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?)`)

var openCodeDefaultHTTPSHosts = map[string]string{
	"openai":     "api.openai.com:443",
	"anthropic":  "api.anthropic.com:443",
	"openrouter": "openrouter.ai:443",
	"deepseek":   "api.deepseek.com:443",
	"google":     "generativelanguage.googleapis.com:443",
	"xai":        "api.x.ai:443",
	"mistral":    "api.mistral.ai:443",
	"groq":       "api.groq.com:443",
}

var openCodeEnvProviderHosts = []struct {
	envVar string
	host   string
}{
	{"OPENAI_API_KEY", "api.openai.com:443"},
	{"ANTHROPIC_API_KEY", "api.anthropic.com:443"},
	{"OPENROUTER_API_KEY", "openrouter.ai:443"},
	{"DEEPSEEK_API_KEY", "api.deepseek.com:443"},
	{"GOOGLE_GENERATIVE_AI_API_KEY", "generativelanguage.googleapis.com:443"},
	{"GEMINI_API_KEY", "generativelanguage.googleapis.com:443"},
}

type openCodeHostConfig struct {
	authJSONReal       string
	configJSONReal     string
	hasAuthJSON        bool
	hasConfigAuth      bool
	hasEnvAuth         bool
	hasHostDB          bool
	dbCoupledOnly      bool
	defaultModel       string
	httpModel          *openCodeLocalModel
	loopbackTarget     *url.URL
	httpCandidates     []string
	httpProviderKey    string
	httpTopKey         string
	httpNestedKey      string
	httpsHosts         []string
	envVars            []string
	modelContextLimits map[string]int64
}

type openCodeProbe struct {
	account domain.AccountState
	mcp     bool
}

func openCodeAccountStatus(body []byte) domain.AccountState {
	var integrations []struct {
		ID          string
		Connections []struct{ Type string }
	}
	if json.Unmarshal(body, &integrations) != nil || integrations == nil {
		return domain.AccountUnknown
	}
	for _, integration := range integrations {
		if strings.TrimSpace(integration.ID) == "" {
			continue
		}
		for _, connection := range integration.Connections {
			if connection.Type == "credential" || connection.Type == "env" {
				return domain.AccountLoggedIn
			}
		}
	}
	return domain.AccountLoggedOut
}

func (c openCodeHostConfig) httpTarget() *url.URL {
	if c.httpModel != nil {
		return c.httpModel.URL
	}
	return c.loopbackTarget
}

func (c openCodeHostConfig) usesConfiguredModel() bool {
	return len(c.httpCandidates) > 0 || c.defaultModel != "" && (c.hasConfigAuth || c.httpTarget() != nil)
}

func (c openCodeHostConfig) matchesConfiguredModel(id string) bool {
	if c.defaultModel != "" {
		return id == c.defaultModel
	}
	return slices.Contains(c.httpCandidates, id)
}

func (c openCodeHostConfig) confirmsConfiguredModel(body []byte) bool {
	for _, line := range strings.Split(string(body), "\n") {
		if c.matchesConfiguredModel(strings.TrimSpace(line)) {
			return true
		}
	}
	return false
}

func inspectOpenCodeCredentials(requestedModel string) openCodeHostConfig {
	dataHome := xdgDir("XDG_DATA_HOME", ".local", "share")
	cfgHome := xdgDir("XDG_CONFIG_HOME", ".config")
	cfg := openCodeHostConfig{defaultModel: requestedModel, modelContextLimits: make(map[string]int64)}
	hostSet := make(map[string]struct{})
	envSet := make(map[string]struct{})
	addHTTPSHost := func(host string) {
		if host == "" {
			return
		}
		lower := strings.ToLower(host)
		if _, exists := hostSet[lower]; !exists {
			hostSet[lower] = struct{}{}
			cfg.httpsHosts = append(cfg.httpsHosts, lower)
		}
	}
	addEnvVar := func(name string) {
		if name == "" || os.Getenv(name) == "" {
			return
		}
		if _, exists := envSet[name]; !exists {
			envSet[name] = struct{}{}
			cfg.envVars = append(cfg.envVars, name)
		}
	}

	if dataHome != "" {
		if resolved, err := filepath.EvalSymlinks(filepath.Join(dataHome, "opencode", "auth.json")); err == nil {
			if raw, ok := readSmallRegularFile(resolved, 512<<10); ok {
				cfg.authJSONReal = resolved
				var entries map[string]json.RawMessage
				if json.Unmarshal(raw, &entries) == nil && len(entries) > 0 {
					cfg.hasAuthJSON = true
					for k := range entries {
						if h := openCodeDefaultHTTPSHosts[strings.ToLower(k)]; h != "" {
							addHTTPSHost(h)
						}
					}
				}
			}
		}
		if info, err := os.Stat(filepath.Join(dataHome, "opencode", "opencode.db")); err == nil && info.Mode().IsRegular() {
			cfg.hasHostDB = true
		}
	}

	if cfgHome != "" {
		if resolved, err := filepath.EvalSymlinks(filepath.Join(cfgHome, "opencode", "opencode.json")); err == nil {
			if raw, ok := readSmallRegularFile(resolved, 512<<10); ok {
				cfg.configJSONReal = resolved
				parseOpenCodeConfigJSON(raw, &cfg, addHTTPSHost, addEnvVar)
			}
		}
	}

	for _, entry := range openCodeEnvProviderHosts {
		if os.Getenv(entry.envVar) != "" {
			cfg.hasEnvAuth = true
			addHTTPSHost(entry.host)
			addEnvVar(entry.envVar)
		}
	}
	cfg.dbCoupledOnly = cfg.hasHostDB && !cfg.hasAuthJSON && !cfg.hasConfigAuth && !cfg.hasEnvAuth && !cfg.usesConfiguredModel()
	return cfg
}

func xdgDir(envKey string, fallbackParts ...string) string {
	if value := strings.TrimSpace(os.Getenv(envKey)); value != "" && filepath.IsAbs(value) {
		return filepath.Clean(value)
	}
	home, _ := os.UserHomeDir()
	if home == "" {
		return ""
	}
	parts := append([]string{home}, fallbackParts...)
	return filepath.Join(parts...)
}

func readSmallRegularFile(path string, limit int64) ([]byte, bool) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, false
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(raw)) > limit {
		return nil, false
	}
	return raw, true
}

type openCodeRawProviderConfig struct {
	Package  string   `json:"package"`
	NPM      string   `json:"npm"`
	Env      []string `json:"env"`
	Settings struct {
		BaseURL string `json:"baseURL"`
		APIKey  string `json:"apiKey"`
	} `json:"settings"`
	Options struct {
		BaseURL string `json:"baseURL"`
		APIKey  string `json:"apiKey"`
	} `json:"options"`
	Models map[string]struct {
		ModelID string `json:"modelID"`
		Limit   struct {
			Context int64 `json:"context"`
		} `json:"limit"`
	} `json:"models"`
}

func parseOpenCodeConfigJSON(raw []byte, cfg *openCodeHostConfig, addHTTPSHost func(string), addEnvVar func(string)) {
	var doc struct {
		Model     string                               `json:"model"`
		Providers map[string]openCodeRawProviderConfig `json:"providers"`
		Provider  map[string]openCodeRawProviderConfig `json:"provider"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return
	}
	cfg.defaultModel = cmp.Or(cfg.defaultModel, strings.TrimSpace(doc.Model))
	defaultProvider, modelID, _ := strings.Cut(cfg.defaultModel, "/")

	inspectBlock := func(topKey string, entries map[string]openCodeRawProviderConfig) {
		if len(entries) == 0 {
			return
		}
		keys := slices.Sorted(maps.Keys(entries))
		for _, key := range keys {
			entry := entries[key]
			if entry.Settings.APIKey != "" || entry.Options.APIKey != "" {
				cfg.hasConfigAuth = true
			}
			for _, envName := range entry.Env {
				if os.Getenv(envName) != "" {
					cfg.hasConfigAuth = true
					addEnvVar(envName)
				}
			}
			for modelKey, modelCfg := range entry.Models {
				if modelCfg.Limit.Context > 0 {
					cfg.modelContextLimits[key+"/"+modelKey] = modelCfg.Limit.Context
				}
			}
			baseURL, nestedKey := strings.TrimSpace(entry.Settings.BaseURL), "settings"
			if baseURL == "" && entry.Options.BaseURL != "" {
				baseURL, nestedKey = strings.TrimSpace(entry.Options.BaseURL), "options"
			}
			if baseURL == "" {
				if h := openCodeDefaultHTTPSHosts[strings.ToLower(key)]; h != "" {
					addHTTPSHost(h)
				}
				continue
			}
			parsed, err := url.Parse(baseURL)
			if err != nil {
				continue
			}
			switch {
			case parsed.Scheme == "http":
				target, err := parseHTTPModelEndpoint(baseURL)
				if err != nil {
					continue
				}
				pkg := cmp.Or(entry.Package, entry.NPM)
				compatible := pkg == "@opencode/ai/providers/openai-compatible" || pkg == "@ai-sdk/openai-compatible"
				loopback := mcpLoopback(target.Hostname())
				if !compatible && !loopback && pkg != "" {
					continue
				}
				if cfg.defaultModel == "" {
					for id := range entry.Models {
						if id != "" {
							cfg.httpCandidates = append(cfg.httpCandidates, key+"/"+id)
						}
					}
					continue
				}
				if key != defaultProvider || modelID == "" {
					continue
				}
				cfg.httpProviderKey = key
				cfg.httpTopKey = topKey
				cfg.httpNestedKey = nestedKey
				if loopback && !compatible {
					cfg.loopbackTarget = target.URL
					cfg.httpModel = nil
				} else {
					upstream := cmp.Or(entry.Models[modelID].ModelID, modelID)
					cfg.httpModel = &openCodeLocalModel{httpModelEndpoint: target, id: upstream}
					cfg.loopbackTarget = nil
				}
			case parsed.Scheme == "https" && parsed.Hostname() != "":
				port := parsed.Port()
				if port == "" {
					port = "443"
				}
				addHTTPSHost(net.JoinHostPort(parsed.Hostname(), port))
			}
		}
	}
	inspectBlock("providers", doc.Providers)
	inspectBlock("provider", doc.Provider)
}

func buildOpenCodeConfigOverlay(hostCfg openCodeHostConfig, proxyAddr string, req domain.RunRequest, systemPromptPath string) ([]byte, error) {
	doc := map[string]any{
		"autoupdate": false,
		"share":      "disabled",
	}
	headless := openCodeTransport() == "opencode-serve"
	if headless {
		permissions := map[string]string{"question": "deny"}
		if req.OpenQuestion == nil {
			permissions[domain.MemberMCPName+"_"+string(domain.ToolProposeTaskDecision)] = "deny"
		}
		doc["permission"] = permissions
	}
	if req.MCPURL != "" && proxyAddr != "" {
		parsed, err := url.Parse(req.MCPURL)
		if err != nil || req.MCPToken == "" {
			return nil, domain.Invalid
		}
		name := domain.MemberMCPName
		if parsed.Path == domain.VerifierMCPPath {
			name = domain.VerifierMCPName
		}
		server := map[string]any{
			"type": "remote",
			"url":  "http://" + proxyAddr + parsed.Path,
			"headers": map[string]string{
				"Authorization": "Bearer {env:AW_OPENCODE_MCP_TOKEN}",
			},
		}
		if headless && req.OpenQuestion != nil && parsed.Path == domain.MemberMCPPath {
			server["protocol"] = "legacy"
			server["codemode"] = false
		}
		doc["mcp"] = map[string]any{"servers": map[string]any{name: server}}
	}
	if target := hostCfg.httpTarget(); target != nil && proxyAddr != "" {
		doc[hostCfg.httpTopKey] = map[string]any{
			hostCfg.httpProviderKey: map[string]any{
				hostCfg.httpNestedKey: map[string]any{
					"baseURL": "http://" + proxyAddr + target.Path,
				},
			},
		}
	}
	if systemPromptPath != "" {
		doc["instructions"] = []string{systemPromptPath}
	}
	return json.Marshal(doc)
}

func (p *Provider) probeOpenCode(ctx context.Context, path string, binding *executableBinding, s *domain.ProviderStatus) {
	if s.Version == "" {
		s.Version = probeOpenCodeVersionOffline(ctx, path, binding)
	}
	if s.Version == "" {
		s.Evidence = "无法探测 OpenCode 版本"
		return
	}
	s.Install = domain.InstallPresent
	hostCfg := inspectOpenCodeCredentials("")
	switch {
	case hostCfg.dbCoupledOnly:
		s.Account = domain.AccountUnknown
		s.Evidence = openCodeDBCoupledMessage
		return
	case !hostCfg.hasAuthJSON && !hostCfg.hasConfigAuth && !hostCfg.hasEnvAuth && !hostCfg.usesConfiguredModel():
		s.Account = domain.AccountLoggedOut
		s.Evidence = "OpenCode 已检测但宿主机未配置可用的只读凭据"
		return
	}
	s.Account = domain.AccountUnknown
	s.Evidence = "OpenCode 已找到凭据配置，尚未获得原生账户回执"
	if binding == nil || binding.check() != nil {
		return
	}
	root, err := os.MkdirTemp("/tmp", "aw-oc-probe-")
	if err != nil {
		return
	}
	work := filepath.Join(root, "work")
	if err := os.Mkdir(work, 0700); err != nil {
		_ = os.RemoveAll(root)
		return
	}
	probe := &openCodeProbe{}
	req := domain.RunRequest{CWD: work, ClaimToken: "opencode-installation-probe"}
	selection := binding.selection
	selection.Version = s.Version
	receipt, err := p.runOpenCodePlatform(ctx, selection, binding, hostCfg, req, nil, probe)
	if receipt.State == domain.RunUnknown {
		s.Evidence = receipt.Reason
		return
	}
	_ = os.RemoveAll(root)
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		s.Evidence = "OpenCode 本地探测超时"
		return
	case receipt.State == domain.RunAborted || errors.Is(ctx.Err(), context.Canceled):
		s.Evidence = "OpenCode 本地探测已取消"
		return
	case err != nil:
		s.Evidence = "OpenCode 本地探测失败"
		var problem domain.Problem
		if receipt.Reason != "" {
			s.Evidence = receipt.Reason
		} else if errors.As(err, &problem) {
			s.Evidence += "，" + strings.TrimPrefix(problem.Message, "OpenCode ")
		}
		return
	}
	s.MCPToolRoute = probe.mcp
	if probe.account != "" {
		s.Account = probe.account
	}
	if s.Account == domain.AccountLoggedIn {
		s.Evidence = "OpenCode 已返回本地账户回执，模型服务未探测"
	} else if s.Account == domain.AccountNotRequired {
		s.Evidence = "OpenCode 已列出配置的模型，使用该配置无需 CLI 登录，模型服务未探测"
	} else if s.Account == domain.AccountLoggedOut {
		s.Evidence = "OpenCode 未识别到可用的账户连接"
	}
}

func (p *Provider) executeOpenCode(ctx context.Context, selection domain.ProviderSelection, binding *executableBinding, req domain.RunRequest, event func(domain.ProviderEvent) error, compact bool) (domain.ExecutionReceipt, error) {
	r := domain.ExecutionReceipt{State: domain.RunNotStarted}
	if compact {
		r.Reason = "OpenCode 不支持独立会话压缩"
		return r, domain.Unavailable
	}
	if req.ClaimToken == "" || !filepath.IsAbs(req.CWD) || (req.NetworkMode != "" && !req.NetworkMode.Valid()) {
		return r, domain.Invalid
	}
	if binding == nil || binding.check() != nil {
		return r, *executableChanged
	}
	hostCfg := inspectOpenCodeCredentials(req.Model)
	if hostCfg.dbCoupledOnly {
		r.Reason = openCodeDBCoupledMessage
		return r, domain.Problem{Code: domain.Unavailable, Message: openCodeDBCoupledMessage}
	}
	if !hostCfg.hasAuthJSON && !hostCfg.hasConfigAuth && !hostCfg.hasEnvAuth && hostCfg.httpTarget() == nil {
		r.Reason = "OpenCode 未检测到可用的只读凭据"
		if len(hostCfg.httpCandidates) > 0 {
			r.Reason = "请为成员指定已配置的 OpenCode 模型"
		}
		return r, domain.Problem{Code: domain.Unavailable, Message: r.Reason}
	}
	r, err := p.runOpenCodePlatform(ctx, selection, binding, hostCfg, req, event, nil)
	if r.State == domain.RunFailed && hostCfg.httpModel != nil && hostCfg.httpModel.unreachable.Load() {
		r.Reason = openCodeUnreachable
	}
	return r, err
}

type openCodeEventAccumulator struct {
	sessionID     string
	hasClaim      func(string) bool
	accept        func(string) error
	activity      *activitySink
	accepted      bool
	text          strings.Builder
	usage         *domain.Usage
	contextWindow *domain.ContextWindowObservation
	generation    string
	defaultModel  string
	contextLimits map[string]int64
	finishedStop  bool
	failReason    string
	tools         map[string]openCodeToolMeta
}

type openCodeToolMeta struct {
	name    string
	kind    domain.LiveToolKind
	summary string
}

type openCodeNDJSONFrame struct {
	Type      string          `json:"type"`
	SessionID string          `json:"sessionID"`
	Part      json.RawMessage `json:"part"`
	Error     json.RawMessage `json:"error"`
}

func (a *openCodeEventAccumulator) acceptSession(sessionID string) error {
	if sessionID != "" && nativeID.MatchString(sessionID) && (a.hasClaim == nil || !a.hasClaim(sessionID)) {
		a.sessionID = sessionID
	}
	if !a.accepted && a.accept != nil {
		if err := a.accept(a.sessionID); err != nil {
			return err
		}
		a.accepted = true
	}
	return nil
}

func (a *openCodeEventAccumulator) apply(raw json.RawMessage) error {
	var frame openCodeNDJSONFrame
	if json.Unmarshal(raw, &frame) != nil || frame.Type == "" {
		return protocolError
	}
	if frame.SessionID != "" && nativeID.MatchString(frame.SessionID) && (a.hasClaim == nil || !a.hasClaim(frame.SessionID)) {
		a.sessionID = frame.SessionID
	}
	switch frame.Type {
	case "step_start":
		return a.acceptSession(a.sessionID)
	case "text":
		var part struct {
			Text string `json:"text"`
		}
		if len(frame.Part) == 0 || json.Unmarshal(frame.Part, &part) != nil {
			return protocolError
		}
		if err := a.acceptSession(a.sessionID); err != nil {
			return err
		}
		a.text.WriteString(part.Text)
		if a.activity != nil && part.Text != "" {
			return a.activity.emit(domain.ProviderActivity{Text: part.Text, Phase: domain.LiveResponding})
		}
		return nil
	case "tool_use":
		var part struct {
			CallID string `json:"callID"`
			Tool   string `json:"tool"`
			State  struct {
				Status string          `json:"status"`
				Input  json.RawMessage `json:"input"`
			} `json:"state"`
		}
		if len(frame.Part) == 0 || json.Unmarshal(frame.Part, &part) != nil {
			return nil
		}
		if err := a.acceptSession(a.sessionID); err != nil {
			return err
		}
		if a.activity == nil || part.CallID == "" {
			return nil
		}
		kind, state, details := a.describeTool(part.CallID, part.Tool, part.State.Status, part.State.Input)
		return a.activity.tool(part.CallID, kind, state, details)
	case "step_finish":
		var part struct {
			Reason        string `json:"reason"`
			Model         string `json:"model"`
			ContextWindow int64  `json:"contextWindow"`
			Tokens        *struct {
				Input     int64 `json:"input"`
				Output    int64 `json:"output"`
				Reasoning int64 `json:"reasoning"`
				Cache     struct {
					Read  int64 `json:"read"`
					Write int64 `json:"write"`
				} `json:"cache"`
			} `json:"tokens"`
		}
		if len(frame.Part) == 0 || json.Unmarshal(frame.Part, &part) != nil {
			return protocolError
		}
		if part.Reason == "stop" || part.Reason == "end_turn" || part.Reason == "" {
			a.finishedStop = true
		}
		var latestTokens int64
		if part.Tokens != nil {
			inTokens := part.Tokens.Input + part.Tokens.Cache.Read + part.Tokens.Cache.Write
			outTokens := part.Tokens.Output + part.Tokens.Reasoning
			latestTokens = inTokens
			if a.usage == nil {
				a.usage = &domain.Usage{}
			}
			a.usage.InputTokens += inTokens
			a.usage.CacheReadTokens += part.Tokens.Cache.Read
			a.usage.OutputTokens += outTokens
		}
		modelName := strings.TrimSpace(part.Model)
		if modelName == "" {
			modelName = a.defaultModel
		}
		win := part.ContextWindow
		if win <= 0 && modelName != "" && a.contextLimits != nil {
			win = a.contextLimits[modelName]
		}
		if a.generation != "" && win > 0 && a.sessionID != "" && modelName != "" &&
			(a.hasClaim == nil || !a.hasClaim(modelName)) && (part.Tokens != nil || part.ContextWindow > 0) {
			var latest *int64
			if part.Tokens != nil && latestTokens > 0 {
				v := latestTokens
				latest = &v
			}
			a.contextWindow = &domain.ContextWindowObservation{
				NativeSessionID: a.sessionID,
				Generation:      a.generation,
				Model:           modelName,
				Basis:           domain.ContextWindowSampled,
				WindowTokens:    win,
				LatestTokens:    latest,
				ObservedAt:      time.Now().UTC(),
			}
		}
		return nil
	case "error":
		var msg struct {
			Data struct {
				Message string `json:"message"`
			} `json:"data"`
			Message string `json:"message"`
		}
		if len(frame.Error) > 0 && json.Unmarshal(frame.Error, &msg) == nil {
			if msg.Data.Message != "" {
				a.failReason = msg.Data.Message
			} else if msg.Message != "" {
				a.failReason = msg.Message
			}
		}
		if a.failReason == "" {
			a.failReason = "OpenCode 报告执行错误"
		}
		return nil
	default:
		return nil
	}
}

func (a *openCodeEventAccumulator) describeTool(id, name, rawStatus string, rawInput json.RawMessage) (domain.LiveToolKind, domain.LiveToolState, domain.LiveToolDetails) {
	if a.tools == nil {
		a.tools = make(map[string]openCodeToolMeta)
	}
	meta, seen := a.tools[id]
	if !seen {
		meta.name = name
		switch strings.ToLower(name) {
		case "read", "glob", "grep", "list":
			meta.kind = domain.LiveRead
		case "edit", "write", "patch", "multiedit":
			meta.kind = domain.LiveEdit
		case "bash", "shell":
			meta.kind = domain.LiveCommand
		default:
			meta.kind = domain.LiveTool
		}
		if len(rawInput) > 0 && len(rawInput) <= 4096 {
			if meta.kind == domain.LiveCommand {
				var in struct {
					Command string `json:"command"`
				}
				if json.Unmarshal(rawInput, &in) == nil {
					meta.summary = commandActivitySummary(in.Command)
				}
			} else if meta.kind == domain.LiveRead || meta.kind == domain.LiveEdit {
				var in struct {
					FilePath string `json:"filePath"`
					Path     string `json:"path"`
				}
				if json.Unmarshal(rawInput, &in) == nil {
					target := in.FilePath
					if target == "" {
						target = in.Path
					}
					meta.summary = a.activity.fileSummary(target)
				}
			}
		}
		a.tools[id] = meta
	}
	state := domain.LiveToolRunning
	switch rawStatus {
	case "pending":
		state = domain.LiveToolPending
	case "running", "in_progress":
		state = domain.LiveToolRunning
	case "completed", "succeeded":
		state = domain.LiveToolSucceeded
	case "error", "failed":
		state = domain.LiveToolFailed
	}
	return meta.kind, state, domain.LiveToolDetails{Name: meta.name, Summary: meta.summary}
}

func stopOpenCodeProcessGroup(w *wire) error {
	if w == nil || w.identity.PGID <= 1 {
		return nil
	}
	return signalIdentity(w.identity)
}

func errorsIsCanceled(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}
