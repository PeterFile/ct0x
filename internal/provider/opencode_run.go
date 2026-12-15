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

	"agentworkspace/internal/domain"
)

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
	authJSONReal   string
	configJSONReal string
	hasAuthJSON    bool
	hasConfigAuth  bool
	hasEnvAuth     bool
	hasHostDB      bool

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
	s.Account = domain.AccountUnknown
	s.Evidence = "尚未获得 OpenCode 原生账户回执"
	if !hostCfg.hasHostDB && !hostCfg.hasAuthJSON && !hostCfg.hasConfigAuth && !hostCfg.hasEnvAuth && !hostCfg.usesConfiguredModel() && os.Getenv("OPENCODE_CONFIG") == "" && os.Getenv("OPENCODE_CONFIG_CONTENT") == "" {
		s.Account = domain.AccountLoggedOut
		s.Evidence = "OpenCode 尚未配置模型或账户"
		return
	}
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
	r, err := p.runOpenCodePlatform(ctx, selection, binding, hostCfg, req, event, nil)
	if r.State == domain.RunFailed && hostCfg.httpModel != nil && hostCfg.httpModel.unreachable.Load() {
		r.Reason = openCodeUnreachable
	}
	return r, err
}
