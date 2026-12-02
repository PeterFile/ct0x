package provider

import (
	"bytes"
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
	if s.ID == "pi" {
		s.PiModel = p.piModelChoice()
	}
	p.beginExecutableProbe(s.ID)
	remembered := false
	defer func() {
		if !remembered {
			p.forgetExecutable(s.ID, s.Path)
		}
	}()
	s.Install, s.Account, s.Connectivity = domain.InstallMissing, domain.AccountUnknown, domain.ConnectivityUnchecked
	s.CheckedAt, s.Trust = time.Now().UTC(), domain.TrustedLocal
	choice := p.choice(s.ID)
	path, explicit, err := p.installation(s.ID, choice)
	switch {
	case errors.Is(err, domain.Invalid):
		s.Install, s.Evidence = domain.InstallIncompatible, "无法确认可执行程序属于此提供方"
		return s
	case errors.Is(err, domain.Conflict):
		s.Install, s.Evidence = domain.InstallIncompatible, "所选可执行路径已指向其他安装"
		return s
	case err != nil:
		s.Evidence = "找不到可执行程序"
		if !explicit {
			s.Evidence = "未找到可确认归属的可执行程序，可使用 --" + s.ID + "-path 指定绝对路径"
		}
		return s
	}
	s.Path = path
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	s.Install = domain.InstallIncompatible
	changedExecutable := s
	changedExecutable.Evidence = "探测期间可执行程序发生变化"
	version, binding := inspectExecutable(s.ID, path)
	if binding == nil || !binding.current() {
		return changedExecutable
	}
	if version == "" && explicit {
		version = proc.Version(ctx, s.ID, path, proc.AllowNativeVersion)
	}
	s.Version = version
	if s.ID == "codex" && version != "" {
		s.Version = "codex-cli " + version
	}
	binding.selection = s.Selection()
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
		if !binding.current() || (ctx.Err() == nil && !binding.matchesMetadata(ctx)) {
			out = changedExecutable
			return
		}
		if !binding.fromMetadata && out.Account == domain.AccountUnknown && !out.Capabilities.Resume {
			return
		}
		if ctx.Err() == nil {
			binding.accountReady = out.Account == domain.AccountLoggedIn || out.Account == domain.AccountNotRequired
			binding.piModel = out.PiModel
			p.rememberExecutable(binding)
			remembered = true
		}
	}()
	root, err := os.MkdirTemp("", "agent-workspace-probe-")
	if err != nil {
		s.Evidence = "无法创建独立探测目录"
		return s
	}
	defer os.RemoveAll(root)
	req := domain.RunRequest{ProviderID: s.ID, SessionID: "probe", CWD: root}
	dir := filepath.Join(root, "run")
	if os.Mkdir(dir, 0700) != nil {
		return s
	}
	var cmd *exec.Cmd
	var source string
	var configured piProbeModel
	var useRPCModel bool
	manual := s.PiModel != (domain.PiModel{})
	if s.ID == "pi" {
		source = hostDir("PI_CODING_AGENT_DIR", ".pi", "agent")
		if manual {
			configured = piProbeModel{Provider: s.PiModel.Provider, ID: s.PiModel.Model}
		} else {
			configured, useRPCModel = piProbeStartupModel(source)
		}
		cmd, err = piProbeCommand(path, dir, source, configured)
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
			Model     *piProbeModel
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
		if state.Model != nil && (useRPCModel || *state.Model == configured) {
			account := probePiAccount(ctx, path, dir, source, cmd, *state.Model)
			if manual || useRPCModel || account == domain.AccountLoggedIn {
				s.Account = account
			}
		} else if manual {
			s.Evidence = "Pi 未确认手动选择的厂商和模型"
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

type piProbeModel struct{ Provider, ID string }

func (m piProbeModel) valid() bool {
	for _, value := range []string{m.Provider, m.ID} {
		if value == "" || value == "unknown" || strings.HasPrefix(value, "-") {
			return false
		}
	}
	return true
}

func piProbeStartupModel(source string) (configured piProbeModel, useRPCModel bool) {
	if _, err := os.Lstat(filepath.Join(source, "auth.json")); os.IsNotExist(err) {
		return piProbeModel{}, true
	}
	data, err := os.ReadFile(filepath.Join(source, "settings.json"))
	var settings struct {
		DefaultProvider, DefaultModel string
		EnabledModels                 []string
	}
	if err != nil || json.Unmarshal(bytes.TrimPrefix(data, []byte("\ufeff")), &settings) != nil || len(settings.EnabledModels) != 0 {
		return piProbeModel{}, false
	}
	return piProbeModel{Provider: settings.DefaultProvider, ID: settings.DefaultModel}, false
}

func piProbeCommand(path, dir, source string, model piProbeModel) (*exec.Cmd, error) {
	home := filepath.Join(dir, "pi-home")
	if err := os.Mkdir(home, 0700); err != nil {
		return nil, err
	}
	if _, err := readOnlyLinks(source, home, "settings.json", "models.json"); err != nil {
		return nil, err
	}
	args := []string{"--mode", "rpc", "--offline", "--no-approve", "--no-session", "--no-context-files", "--no-skills",
		"--no-prompt-templates", "--no-themes", "--no-extensions", "--no-builtin-tools", "--no-mcp"}
	if model.valid() {
		args = append(args, "--provider", model.Provider, "--model", model.ID)
	}
	cmd := piProbeIsolatedCommand(path, args, dir)
	cmd.Env = append(os.Environ(), "PATH="+proc.UserPath(), "PI_CODING_AGENT_DIR="+home, "PI_OFFLINE=1", "TMPDIR="+dir,
		"AW_MEMBER_MCP_URL=", "AW_MEMBER_MCP_TOKEN=", "AW_MEMBER_MCP_BINDING_FILE=")
	return cmd, nil
}

func probePiAccount(ctx context.Context, path, dir, source string, rpc *exec.Cmd, model piProbeModel) domain.AccountState {
	if !model.valid() {
		return domain.AccountUnknown
	}
	isolated := piProbeIsolatedCommand(path, []string{"auth", "check", "--provider", model.Provider, "--model", model.ID, "--json", "--no-refresh"}, dir)
	cmd := exec.CommandContext(ctx, isolated.Path, isolated.Args[1:]...)
	cmd.Env = append(rpc.Env, "PI_CODING_AGENT_DIR="+source)
	cmd.Dir, cmd.WaitDelay = rpc.Dir, time.Second
	data, err := cmd.Output()
	var auth struct{ Status, Provider, AuthType, Reason string }
	if ctx.Err() != nil || json.Unmarshal(data, &auth) != nil || auth.Provider != model.Provider {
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
