package provider

import (
	"context"
	"encoding/json"
	"errors"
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

func (p *Provider) probeOne(ctx context.Context, s domain.ProviderStatus, min [3]int) (out domain.ProviderStatus) {
	s.Install, s.Account, s.Connectivity = domain.InstallMissing, domain.AccountUnknown, domain.ConnectivityUnchecked
	s.CheckedAt, s.Trust = time.Now().UTC(), domain.TrustedLocal
	path, err := p.executable(s.ID)
	if err != nil {
		s.Evidence = "找不到可执行程序"
		return s
	}
	s.Path = path
	file, err := os.Stat(path)
	if err != nil {
		s.Evidence = "无法确认可执行程序"
		return s
	}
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
	binding := executableBinding{selection: s.Selection(), file: file}
	changedExecutable := s
	changedExecutable.Install, changedExecutable.Version = domain.InstallIncompatible, ""
	changedExecutable.Evidence = "探测期间可执行程序发生变化"
	if !binding.current() {
		return changedExecutable
	}
	defer func() {
		if !p.rememberExecutable(binding) {
			out = changedExecutable
		}
	}()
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
			Model     *struct{ Provider, ID string }
		}
		if err != nil || json.Unmarshal(data, &state) != nil || !nativeID.MatchString(state.SessionID) {
			s.Evidence = "Pi 未返回原生会话状态"
			return s
		}
		s.Evidence = "Pi 本地 RPC 已握手，模型服务未探测"
		var history struct{ Entries []json.RawMessage }
		if data, err := piResponse(w, "get_entries", map[string]any{}); err == nil &&
			json.Unmarshal(data, &history) == nil && history.Entries != nil {
			s.Capabilities.Resume = true
		}
		if state.Model != nil {
			s.Account = probePiAccount(ctx, path, root, dir, state.Model.Provider, state.Model.ID)
		}
		switch s.Account {
		case domain.AccountLoggedIn:
			s.Evidence = "Pi 本地 RPC 已握手，当前模型的凭据就绪，模型服务未探测"
		case domain.AccountLoggedOut:
			s.Evidence = "Pi 本地 RPC 已握手，当前模型未配置凭据"
		}
		return s
	}
	c := codexProtocol{w: w}
	if err := c.initialize(); err != nil {
		s.Evidence = "Codex 未返回有效握手"
		return s
	}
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
		}
	}
	return s
}

func probePiAccount(ctx context.Context, path, root, dir, provider, model string) domain.AccountState {
	for _, value := range []string{provider, model} {
		if value == "" || value == "unknown" || strings.HasPrefix(value, "-") {
			return domain.AccountUnknown
		}
	}
	home := filepath.Join(dir, "pi-home")
	authFile := filepath.Join(home, "auth.json")
	protected := []string{hostDir("PI_CODING_AGENT_DIR", ".pi", "agent"), authFile}
	if resolved, err := filepath.EvalSymlinks(authFile); err == nil {
		protected = append(protected, resolved)
	}
	isolated := isolatedCommand(path, []string{"auth", "check", "--provider", provider, "--model", model, "--json", "--no-refresh"},
		[]string{dir}, protected)
	cmd := exec.CommandContext(ctx, isolated.Path, isolated.Args[1:]...)
	cmd.Env = append(os.Environ(), "PI_CODING_AGENT_DIR="+home, "PI_OFFLINE=1", "TMPDIR="+dir)
	cmd.Dir, cmd.WaitDelay = root, time.Second
	data, err := cmd.Output()
	var auth struct{ Status, Provider, AuthType, Reason string }
	if ctx.Err() != nil || json.Unmarshal(data, &auth) != nil || auth.Provider != provider {
		return domain.AccountUnknown
	}
	if err == nil && auth.Status == "ready" && (auth.AuthType == "oauth" || auth.AuthType == "api_key") {
		return domain.AccountLoggedIn
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 &&
		auth.Status == "not_ready" && auth.Reason == "credentials_not_configured" {
		return domain.AccountLoggedOut
	}
	return domain.AccountUnknown
}
