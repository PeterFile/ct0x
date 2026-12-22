package provider

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"agentworkspace/internal/domain"
)

var openCodeVersionExtract = regexp.MustCompile(`([0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?)`)

type openCodeHostConfig struct {
	defaultModel string
	candidates   []string
}

type openCodeProbe struct {
	models  []domain.ProviderModel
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

func (c openCodeHostConfig) usesConfiguredModel() bool {
	return len(c.candidates) > 0
}

func (c openCodeHostConfig) matchesConfiguredModel(id string) bool {
	if c.defaultModel != "" {
		return id == c.defaultModel
	}
	return slices.Contains(c.candidates, id)
}

func openCodeConfiguredModels() openCodeHostConfig {
	var cfg openCodeHostConfig
	if raw := os.Getenv("OPENCODE_CONFIG_CONTENT"); raw != "" {
		parseOpenCodeConfigJSON([]byte(raw), &cfg)
		return cfg
	}
	path := os.Getenv("OPENCODE_CONFIG")
	if path == "" {
		dir := xdgDir("XDG_CONFIG_HOME", ".config")
		if dir == "" {
			return cfg
		}
		path = filepath.Join(dir, "opencode", "opencode.json")
	}
	if raw, ok := readSmallRegularFile(path, 512<<10); ok {
		parseOpenCodeConfigJSON(raw, &cfg)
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
	Env      []string `json:"env"`
	Settings struct {
		BaseURL string `json:"baseURL"`
		APIKey  string `json:"apiKey"`
	} `json:"settings"`
	Options struct {
		BaseURL string `json:"baseURL"`
		APIKey  string `json:"apiKey"`
	} `json:"options"`
	Models map[string]json.RawMessage `json:"models"`
}

func parseOpenCodeConfigJSON(raw []byte, cfg *openCodeHostConfig) {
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

	for _, entries := range []map[string]openCodeRawProviderConfig{doc.Providers, doc.Provider} {
		for key, entry := range entries {
			if cfg.defaultModel != "" && (key != defaultProvider || modelID == "") {
				continue
			}
			base := strings.TrimSpace(cmp.Or(entry.Settings.BaseURL, entry.Options.BaseURL))
			configured := strings.HasPrefix(base, "http://") || entry.Settings.APIKey != "" || entry.Options.APIKey != "" ||
				slices.ContainsFunc(entry.Env, func(k string) bool { return os.Getenv(k) != "" })
			if !configured {
				continue
			}
			if cfg.defaultModel != "" {
				cfg.candidates = []string{cfg.defaultModel}
				return
			}
			for id := range entry.Models {
				if id != "" {
					cfg.candidates = append(cfg.candidates, key+"/"+id)
				}
			}
		}
	}
}

func (p *openCodeDriver) probeOpenCode(ctx context.Context, path string, binding *executableBinding, s *domain.ProviderStatus) {
	if s.Version == "" {
		s.Version = probeOpenCodeVersionOffline(ctx, path, binding)
	}
	if s.Version == "" {
		s.Evidence = "无法探测 OpenCode 版本"
		return
	}
	s.Install = domain.InstallPresent
	hostCfg := openCodeConfiguredModels()
	s.Account = domain.AccountUnknown
	s.Evidence = "尚未获得 OpenCode 原生账户回执"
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
	s.Models = probe.models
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

func (p *openCodeDriver) executeCLI(ctx context.Context, selection domain.ProviderSelection, binding *executableBinding, req domain.RunRequest, event func(domain.ProviderEvent) error, compact bool) (domain.ExecutionReceipt, error) {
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
	return p.runOpenCodePlatform(ctx, selection, binding, openCodeHostConfig{}, req, event, nil)
}
