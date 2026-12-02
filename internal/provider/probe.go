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
	"sync"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/proc"
)

var versionPattern = regexp.MustCompile(`^([0-9]+)\.([0-9]+)\.([0-9]+)(-[A-Za-z0-9.-]+)?(?:\+[A-Za-z0-9.-]+)?$`)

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
	return match[4] == ""
}

func (p *Provider) Probe(ctx context.Context) ([]domain.ProviderStatus, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	proc.Forget()
	out := make([]domain.ProviderStatus, len(nativeCLIs))
	var probes sync.WaitGroup
	for i, cli := range nativeCLIs {
		probes.Go(func() { out[i] = p.probeOne(ctx, cli) })
	}
	probes.Wait()
	return out, ctx.Err()
}

func (p *Provider) ProbeProvider(ctx context.Context, id string) (domain.ProviderStatus, error) {
	for _, cli := range nativeCLIs {
		if cli.id == id {
			status := p.probeOne(ctx, cli)
			return status, ctx.Err()
		}
	}
	return domain.ProviderStatus{}, domain.Invalid
}

func (p *Provider) probeOne(ctx context.Context, cli nativeCLI) (out domain.ProviderStatus) {
	s := domain.ProviderStatus{ID: cli.id, Name: cli.name, Transport: cli.transport}
	s.Install, s.Account, s.Connectivity = domain.InstallMissing, domain.AccountUnknown, domain.ConnectivityUnchecked
	s.CheckedAt, s.Trust = time.Now().UTC(), domain.TrustedLocal
	choice := p.choice(s.ID)
	path, err := p.executable(s.ID, choice)
	switch {
	case errors.Is(err, domain.Invalid):
		s.Install, s.Evidence = domain.InstallIncompatible, "无法确认可执行程序属于此提供方"
		return s
	case errors.Is(err, domain.Conflict):
		s.Install, s.Evidence = domain.InstallIncompatible, "所选可执行路径已指向其他安装"
		return s
	case err != nil:
		s.Evidence = "找不到可执行程序"
		return s
	}
	file, err := os.Stat(path)
	if err != nil {
		s.Evidence = "无法确认可执行程序"
		return s
	}
	s.Path = path
	defer func() {
		if out.Install != domain.InstallPresent {
			p.forgetExecutable(s.ID, path)
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	metadata := proc.Version(ctx, s.ID, path, proc.MetadataOnly)
	version := metadata
	if version == "" {
		version = proc.Version(ctx, s.ID, path, proc.AllowNativeVersion)
	}
	s.Version = version
	if s.ID == "codex" && version != "" {
		s.Version = "codex-cli " + version
	}
	s.Install = domain.InstallIncompatible
	changedExecutable := s
	changedExecutable.Version = ""
	changedExecutable.Evidence = "探测期间可执行程序发生变化"
	binding := executableBinding{selection: s.Selection(), file: file, fromMetadata: metadata != ""}
	if !binding.current() {
		return changedExecutable
	}
	if choice.Version != "" && version != choice.Version {
		s.Evidence = "所选版本已变化或无法确认，请重新选择"
		return s
	}
	if !supported(version, cli.minimum) {
		s.Evidence = "无法确认程序版本兼容"
		return s
	}
	s.Install = domain.InstallPresent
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
	data, err := c.call("account/read", map[string]bool{"refreshToken": false}, nil)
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
	cmd.Env = append(os.Environ(), "PATH="+proc.UserPath(), "PI_CODING_AGENT_DIR="+home, "PI_OFFLINE=1", "TMPDIR="+dir)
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
