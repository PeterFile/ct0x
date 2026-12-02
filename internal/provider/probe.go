package provider

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

var versionPattern = regexp.MustCompile(`^(?:codex-cli )?([0-9]+)\.([0-9]+)\.([0-9]+)(?:[-+][A-Za-z0-9.-]+)?$`)

func supported(version string, min [3]int) bool {
	match := versionPattern.FindStringSubmatch(version)
	if match == nil {
		return false
	}
	for i, expected := range min {
		n, err := strconv.Atoi(match[i+1])
		if err != nil {
			return false
		}
		if n != expected {
			return n > expected
		}
	}
	return !strings.Contains(strings.TrimPrefix(version, "codex-cli "), "-")
}

func (p *Provider) Probe(ctx context.Context) ([]domain.ProviderStatus, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := []domain.ProviderStatus{
		{ID: "pi", Name: "Pi", Transport: "rpc"},
		{ID: "codex", Name: "Codex", Transport: "app-server"},
	}
	results := make(chan domain.ProviderStatus, len(out))
	for i, s := range out {
		min := [3]int{1, 5, 2}
		if i == 1 {
			min = [3]int{0, 172, 0}
		}
		go func() { results <- p.probeOne(ctx, s, min) }()
	}
	for range out {
		s := <-results
		if s.ID == "pi" {
			out[0] = s
		} else {
			out[1] = s
		}
	}
	return out, ctx.Err()
}

func (p *Provider) probeOne(ctx context.Context, s domain.ProviderStatus, min [3]int) domain.ProviderStatus {
	s.Install, s.Account, s.Connectivity = domain.InstallMissing, domain.AccountUnknown, domain.ConnectivityUnchecked
	s.CheckedAt = time.Now().UTC()
	path, err := p.executable(s.ID)
	if err != nil {
		s.Evidence = "找不到可执行程序"
		return s
	}
	s.Path = path
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, path, "--version").Output()
	s.Version = strings.TrimSpace(string(data))
	if err != nil || !supported(s.Version, min) {
		s.Install = domain.InstallIncompatible
		s.Evidence = "程序未报告受支持的版本"
		return s
	}
	s.Install = domain.InstallPresent
	root, err := os.MkdirTemp("", "agent-workspace-probe-")
	if err != nil {
		s.Evidence = "无法创建独立探测目录"
		return s
	}
	defer os.RemoveAll(root)
	probe := New(p.piPath, p.codexPath, root)
	req := domain.RunRequest{ProviderID: s.ID, SessionID: "probe", CWD: root}
	dir := filepath.Join(root, "run")
	if os.Mkdir(dir, 0700) != nil {
		return s
	}
	var cmd *exec.Cmd
	if s.ID == "pi" {
		var cleanup func()
		cmd, cleanup, err = probe.piCommand(path, dir, req, true, "")
		if cleanup != nil {
			defer cleanup()
		}
	} else {
		cmd, err = codexCommand(path, dir, req)
	}
	if err != nil {
		s.Evidence = "无法准备只读探测环境"
		return s
	}
	cmd.Dir = root
	w, err := startWire(ctx, cmd, nil)
	if err != nil {
		s.Evidence = "无法启动只读协议探测"
		return s
	}
	defer w.close()
	if s.ID == "pi" {
		data, err := piResponse(w, "get_state", map[string]any{})
		var state struct {
			SessionID string
			Model     *struct{ Provider string }
		}
		if err != nil || json.Unmarshal(data, &state) != nil || !nativeID.MatchString(state.SessionID) {
			s.Evidence = "Pi 未返回原生会话状态"
			return s
		}
		s.Connectivity = domain.ConnectivityUnchecked
		s.Evidence = "Pi 本地 RPC 已握手，模型服务未探测"
		if _, err := piResponse(w, "get_entries", map[string]any{}); err == nil {
			s.Capabilities.Resume = true
			s.Capabilities.AppendInput = true
		}
		accountProviders := []string{"openai-codex"}
		if state.Model != nil && state.Model.Provider == "openai" {
			accountProviders = append(accountProviders, "openai")
		}
		for _, accountProvider := range accountProviders {
			cmd := isolatedCommand(path, []string{"auth", "check", "--provider", accountProvider, "--json", "--no-refresh"},
				[]string{dir}, []string{hostDir("PI_CODING_AGENT_DIR", ".pi", "agent")})
			cmd.Env = append(os.Environ(), "PI_CODING_AGENT_DIR="+filepath.Join(dir, "pi-home"), "PI_OFFLINE=1", "TMPDIR="+dir)
			cmd.Dir = root
			authWire, err := startWire(ctx, cmd, nil)
			if err != nil {
				continue
			}
			var auth struct{ Status, Provider, AuthType string }
			err = authWire.read(&auth)
			authWire.close()
			if err == nil && auth.Provider == accountProvider &&
				auth.Status == "ready" && (auth.AuthType == "oauth" || auth.AuthType == "api_key") {
				s.Account = domain.AccountLoggedIn
				s.Evidence = "Pi 本地 RPC 已握手，凭据就绪（" + accountProvider + "），模型服务未探测"
				break
			}
		}
		return s
	}
	c := codexProtocol{w: w}
	if err := c.initialize(); err != nil {
		s.Evidence = "Codex 未返回有效握手"
		return s
	}
	s.Connectivity = domain.ConnectivityUnchecked
	s.Evidence = "Codex 本地 App Server 已握手，模型服务未探测"
	data, err = c.call("account/read", map[string]bool{"refreshToken": false}, nil)
	var acct struct {
		Account            *struct{ Type string }
		RequiresOpenaiAuth *bool
	}
	if err == nil && json.Unmarshal(data, &acct) == nil && acct.RequiresOpenaiAuth != nil {
		switch {
		case acct.Account != nil && acct.Account.Type != "":
			s.Account = domain.AccountLoggedIn
		case !*acct.RequiresOpenaiAuth:
			s.Account = domain.AccountNotRequired
		default:
			s.Account = domain.AccountLoggedOut
		}
	}
	if data, err := c.call("thread/list", map[string]any{"limit": 1}, nil); err == nil {
		var result struct{ Data []json.RawMessage }
		if json.Unmarshal(data, &result) == nil && result.Data != nil {
			s.Capabilities.Resume = true
			s.Capabilities.AppendInput = true
		}
	}
	return s
}
