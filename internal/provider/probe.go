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
	"sync"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/proc"
)

var versionPattern = regexp.MustCompile(`^([0-9]+)\.([0-9]+)\.([0-9]+)(-[A-Za-z0-9.-]+)?(?:\+[A-Za-z0-9.-]+)?$`)

const probeTimeout = 12 * time.Second
const codexOptionalProbeTimeout = time.Second
const openCodeProbeTimeout = 25 * time.Second
const openCodeBatchProbeTimeout = 8 * time.Second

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

func verifyCLICompatibility(ctx context.Context, cli nativeCLI, binding *executableBinding) bool {
	version := binding.version()
	if supported(version, cli.minimum) {
		return true
	}
	if cli.id != "pi" || !versionPattern.MatchString(version) {
		return false
	}
	if !binding.piNative.ready {
		probeNativePiControl(ctx, binding)
	}
	return binding.piNative.ready && binding.current()
}

func (p *Provider) Probe(ctx context.Context) ([]domain.ProviderStatus, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	proc.Forget()
	clis := append([]nativeCLI(nil), nativeCLIs...)
	for _, cli := range managedExtraCLIs {
		if p.choice(cli.id).Path != "" || proc.FindTool(cli.id) != "" {
			clis = append(clis, cli)
		}
	}
	out := make([]domain.ProviderStatus, len(clis))
	var probes sync.WaitGroup
	for i, cli := range clis {
		probes.Go(func() {
			timeout := probeTimeout
			if cli.id == "opencode" {
				timeout = openCodeBatchProbeTimeout
				if deadline, ok := ctx.Deadline(); ok {
					timeout = min(timeout, time.Until(deadline)*4/5)
				}
			}
			out[i] = p.probeOne(ctx, cli, timeout)
		})
	}
	probes.Wait()
	return out, ctx.Err()
}

func (p *Provider) ProbeProvider(ctx context.Context, id string) (domain.ProviderStatus, error) {
	if cli, ok := managedCLIByID(id); ok {
		timeout := probeTimeout
		if cli.id == "opencode" {
			timeout = openCodeProbeTimeout
		}
		status := p.probeOne(ctx, cli, timeout)
		return status, ctx.Err()
	}
	return domain.ProviderStatus{}, domain.Invalid
}

func (p *Provider) probeOne(ctx context.Context, cli nativeCLI, timeout time.Duration) (out domain.ProviderStatus) {
	parent := ctx
	s := domain.ProviderStatus{ID: cli.id, Name: cli.name, Transport: cli.transport}
	if s.ID == "pi" {
		s.PiModel = p.piModelChoice()
	}
	p.beginExecutableProbe(s.ID)
	remembered := false
	defer func() {
		if !remembered && parent.Err() == nil {
			p.forgetExecutable(s.ID, s.Path)
		}
	}()
	s.Install, s.Account, s.Connectivity = domain.InstallMissing, domain.AccountUnknown, domain.ConnectivityUnchecked
	s.CheckedAt, s.Trust = time.Now().UTC(), domain.TrustedLocal
	choice := p.choice(s.ID)
	path, allowNativeVersion, err := p.installation(s.ID, choice)
	switch {
	case errors.Is(err, domain.Invalid):
		s.Install, s.Evidence = domain.InstallIncompatible, "无法确认可执行程序属于此提供方"
		return s
	case errors.Is(err, domain.Conflict):
		s.Install, s.Evidence = domain.InstallIncompatible, "所选可执行路径已指向其他安装"
		return s
	case err != nil:
		s.Evidence = "找不到可执行程序"
		if !allowNativeVersion && choice.Path == "" {
			s.Evidence = "未找到可确认归属的可执行程序，可使用 --" + s.ID + "-path 指定绝对路径"
		}
		return s
	}
	s.Path = path
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	s.Install = domain.InstallIncompatible
	changedExecutable := s
	changedExecutable.Evidence = "探测期间可执行程序发生变化"
	binding := inspectExecutable(s.ID, path)
	if binding == nil || !binding.current() {
		return changedExecutable
	}
	version := binding.version()
	selected := choice.Path != ""
	isManagedExtra := s.ID == "claude" || s.ID == "opencode"
	if selected || (version == "" && allowNativeVersion) || (s.ID == "pi" && nativePiCandidate(binding)) || isManagedExtra {
		binding.contentSHA256 = binding.digest(ctx)
		if binding.contentSHA256 == "" || !binding.current() {
			return changedExecutable
		}
	}
	if selected && binding.contentSHA256 != choice.ContentSHA256 {
		s.Evidence = "无法确认所选可执行文件与已验证内容一致，请恢复原文件或重新选择安装"
		return s
	}
	if version == "" {
		switch {
		case selected && !isManagedExtra:
			version = proc.ProbeBoundNativeVersion(ctx, path, binding.current)
		case allowNativeVersion:
			version = proc.Version(ctx, s.ID, path, proc.AllowNativeVersion)
		}
	}
	s.Version = version
	if s.ID == "codex" && version != "" {
		s.Version = "codex-cli " + version
	}
	binding.selection.Version = s.Version
	if !binding.current() {
		return changedExecutable
	}
	if selected && (!isManagedExtra || version != "") && version != choice.Version {
		s.Evidence = "所选版本已变化或无法确认，请重新选择"
		return s
	}
	if (!isManagedExtra || version != "") && !verifyCLICompatibility(ctx, cli, binding) {
		s.Evidence = "无法确认程序版本兼容"
		return s
	}
	if binding.fromMetadata {
		s.Install = domain.InstallPresent
	}
	bindingCtx := ctx
	defer func() {
		if !binding.current() || (bindingCtx.Err() == nil && !binding.matchesMetadata(bindingCtx)) {
			out = changedExecutable
			return
		}
		if out.Install != domain.InstallPresent {
			return
		}
		remember := bindingCtx.Err() == nil && (binding.fromMetadata || out.Account != domain.AccountUnknown || out.Capabilities.Resume || isManagedExtra)
		if remember && out.ID == "pi" {
			if !binding.piNative.ready {
				probeNativePiControl(parent, binding)
			}
			if !binding.current() {
				out = changedExecutable
				return
			}
		}
		out.ExecutableIdentity = binding.identity(binding.contentSHA256)
		if out.ID == "codex" {
			out.NativeExecution = codexInstalledNativeReadiness(ctx, out.Version, path, p.runtimeDir)
		}
		if remember {
			if selected && binding.fromMetadata {
				out.DiscoveredExecutableIdentity = binding.identity("")
			}
			binding.selection = out.Selection()
			binding.accountReady = out.Account == domain.AccountLoggedIn || out.Account == domain.AccountNotRequired
			binding.codexSteer = out.Capabilities.AppendInput
			if out.ID == "pi" {
				out.NativeExecution = nativePiReadiness(binding)
			}
			p.rememberExecutable(binding)
			remembered = true
		}
	}()
	if isManagedExtra {
		if s.ID == "claude" {
			p.probeClaude(ctx, path, binding, &s)
		} else {
			p.probeOpenCode(ctx, path, binding, &s)
		}
		if s.Version == "" {
			s.Install = domain.InstallIncompatible
			if s.Evidence == "" {
				s.Evidence = "无法确认程序版本兼容"
			}
			return s
		}
		if selected && s.Version != choice.Version {
			s.Install = domain.InstallIncompatible
			s.Evidence = "所选版本已变化或无法确认，请重新选择"
			return s
		}
		binding.selection.Version = s.Version
		if !supported(s.Version, cli.minimum) {
			s.Install = domain.InstallIncompatible
			s.Evidence = "无法确认程序版本兼容"
			return s
		}
		return s
	}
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
	var configured domain.PiModel
	var catalog piCatalog
	var profile piProfile
	var useRPCModel bool
	manual := s.PiModel != (domain.PiModel{})
	if s.ID == "pi" {
		source = hostDir("PI_CODING_AGENT_DIR", ".pi", "agent")
		profile = piProfileRevision(source)
		catalog, err = readPiCatalog(source)
		if err != nil {
			s.Evidence = "Pi 模型配置无法安全读取，请检查配置并重新检测"
			return s
		}
		configured, useRPCModel = piProbeStartupModel(source)
		s.PiDefaultModel = configured
		if manual {
			configured, useRPCModel = s.PiModel, false
		}
		s.PiModels = catalog.candidates(source, s.PiDefaultModel)
		var modelArgs []string
		if configured.Valid() {
			modelArgs = []string{"--provider", configured.Provider, "--model", configured.Model}
		}
		cmd, err = piProbeCommand(path, dir, source, modelArgs...)
	} else {
		cmd, err = codexCommand(path, dir, req)
	}
	if err != nil {
		s.Evidence = "无法准备只读探测环境"
		return s
	}
	cmd.Dir = root
	var launch func(domain.ProviderEvent) error
	if binding.contentSHA256 != "" {
		launch = binding.launchGate(nil)
	}
	w, err := startWire(ctx, cmd, launch)
	if err == executableChanged {
		return changedExecutable
	}
	if err != nil {
		s.Evidence = "无法启动只读协议探测"
		return s
	}
	defer w.close()
	if s.ID == "pi" {
		state, err := readPiState(w)
		if err != nil {
			s.Evidence = "Pi 未返回原生会话状态"
			return s
		}
		s.Install, s.MCPToolRoute = domain.InstallPresent, true
		s.PiResolvedModel = state.model()
		defaultModel := configured
		if useRPCModel {
			defaultModel = s.PiResolvedModel
			s.PiDefaultModel = defaultModel
		}
		binding.piAccount = piAccountBinding{
			model: s.PiResolvedModel, defaultModel: defaultModel, source: source,
			api: state.Model.API, baseURL: state.Model.BaseURL, config: catalog.file, profile: profile,
		}
		s.PiConfigRevision = binding.piAccount.revision()
		s.PiModels = catalog.candidates(source, s.PiDefaultModel, s.PiResolvedModel)
		binding.piModels = s.PiModels
		if !binding.piAccount.current() {
			s.Evidence = piConfigChanged.Message
			return s
		}
		s.Evidence = "Pi 本地 RPC 已握手，模型服务未探测"
		var history struct{ Entries []json.RawMessage }
		if data, err := piResponse(w, "get_entries", map[string]any{}); err == nil &&
			json.Unmarshal(data, &history) == nil && history.Entries != nil {
			s.Capabilities.Resume = true
		}
		if s.PiResolvedModel.Valid() && (useRPCModel || s.PiResolvedModel == configured) {
			if !binding.current() {
				return changedExecutable
			}
			account := probePiAccount(ctx, path, dir, source, s.PiResolvedModel)
			if manual || useRPCModel || account == domain.AccountLoggedIn {
				s.Account = account
			}
		} else if manual {
			s.Evidence = "Pi 未确认手动选择的厂商和模型"
		}
		switch s.Account {
		case domain.AccountLoggedIn:
			s.PiAccountProvider = s.PiResolvedModel.Provider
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
	s.Install, s.MCPToolRoute = domain.InstallPresent, true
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
		if ctx.Err() == nil {
			bindingCtx = parent
		}
	}
	capabilityCtx, cancelCapabilities := context.WithTimeout(ctx, codexOptionalProbeTimeout)
	defer cancelCapabilities()
	w.ctx = capabilityCtx
	if data, err := c.call("thread/list", map[string]any{"limit": 1}, nil); err == nil {
		var result struct{ Data []json.RawMessage }
		if json.Unmarshal(data, &result) == nil && result.Data != nil {
			s.Capabilities.Resume = true
		}
	}
	if s.Capabilities.Resume {
		s.Capabilities.AppendInput = probeCodexSteer(&c)
	}
	return s
}

func piProbeStartupModel(source string) (configured domain.PiModel, useRPCModel bool) {
	_, authErr := os.Lstat(filepath.Join(source, "auth.json"))
	data, err := os.ReadFile(filepath.Join(source, "settings.json"))
	var settings struct {
		DefaultProvider, DefaultModel string
		EnabledModels                 []string
	}
	if err != nil || json.Unmarshal(bytes.TrimPrefix(data, []byte("\ufeff")), &settings) != nil || len(settings.EnabledModels) != 0 {
		return domain.PiModel{}, os.IsNotExist(authErr)
	}
	configured = domain.PiModel{Provider: settings.DefaultProvider, Model: settings.DefaultModel}
	return configured, !configured.Valid() && os.IsNotExist(authErr)
}

func (b *executableBinding) resolvePiModelReference(ctx context.Context, ref string) (domain.PiModel, error) {
	if err := b.check(); err != nil {
		return domain.PiModel{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	dir, err := os.MkdirTemp("", "agent-workspace-probe-")
	if err != nil {
		return domain.PiModel{}, err
	}
	defer os.RemoveAll(dir)
	args := []string{"--model", ref}
	for _, candidate := range b.piModels {
		if ref == candidate.Provider+"/"+candidate.Model {
			args = []string{"--provider", candidate.Provider, "--model", candidate.Model}
			break
		}
	}
	cmd, err := piProbeCommand(b.selection.Path, dir, b.piAccount.source, args...)
	if err != nil {
		return domain.PiModel{}, err
	}
	cmd.Dir = dir
	w, err := startWire(ctx, cmd, b.launchGate(nil))
	if err != nil {
		return domain.PiModel{}, err
	}
	defer w.close()
	state, err := readPiState(w)
	if err != nil {
		return domain.PiModel{}, err
	}
	return state.model(), b.check()
}

func piProbeCommand(path, dir, source string, modelArgs ...string) (*exec.Cmd, error) {
	home := filepath.Join(dir, "pi-home")
	if err := os.Mkdir(home, 0700); err != nil {
		return nil, err
	}
	if _, err := readOnlyLinks(source, home, "settings.json", "models.json"); err != nil {
		return nil, err
	}
	args := []string{"--mode", "rpc", "--offline", "--no-approve", "--no-session", "--no-context-files", "--no-skills",
		"--no-prompt-templates", "--no-themes", "--no-extensions", "--no-tools", "--no-mcp"}
	cmd := piProbeIsolatedCommand(path, append(args, modelArgs...), dir, source)
	cmd.Env = piProbeEnvironment(home, dir)
	return cmd, nil
}

func piProbeEnvironment(home, dir string) []string {
	return append(os.Environ(), "PATH="+proc.UserPath(), "PI_CODING_AGENT_DIR="+home, "PI_OFFLINE=1", "TMPDIR="+dir,
		"AW_MEMBER_MCP_URL=", "AW_MEMBER_MCP_TOKEN=", "AW_MEMBER_MCP_BINDING_FILE=", "AW_PRIVATE_MOUNT_SOURCE=", "AW_PRIVATE_MOUNT_TARGET=")
}

func probePiAccount(ctx context.Context, path, dir, source string, model domain.PiModel) domain.AccountState {
	isolated := piProbeIsolatedCommand(path, []string{"auth", "check", "--provider", model.Provider, "--model", model.Model, "--json", "--no-refresh"}, dir, source)
	cmd := exec.CommandContext(ctx, isolated.Path, isolated.Args[1:]...)
	cmd.Env = piProbeEnvironment(source, dir)
	cmd.Dir, cmd.WaitDelay = dir, time.Second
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
