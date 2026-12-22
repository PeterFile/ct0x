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

type cliProbe struct {
	status                domain.ProviderStatus
	handshake             func(context.Context, string, *executableBinding, *domain.ProviderStatus)
	prepareBinding        func(context.Context, *executableBinding)
	verifiedBeforeTimeout bool
}

func (p *codexDriver) Probe(ctx context.Context) (domain.ProviderStatus, error) {
	probe := &cliProbe{}
	probe.handshake = probe.probeCodex
	return p.probeOne(ctx, probeTimeout, probe), ctx.Err()
}

func (p *piDriver) Probe(ctx context.Context) (domain.ProviderStatus, error) {
	probe := &cliProbe{handshake: p.probePi, prepareBinding: probeNativePiControl}
	probe.status.Connection.SelectedModel = p.piModelChoice()
	return p.probeOne(ctx, probeTimeout, probe), ctx.Err()
}

func (p *claudeDriver) Probe(ctx context.Context) (domain.ProviderStatus, error) {
	return p.probeOne(ctx, probeTimeout, &cliProbe{handshake: p.probeClaude}), ctx.Err()
}

func (p *openCodeDriver) Probe(ctx context.Context) (domain.ProviderStatus, error) {
	return p.probeOne(ctx, openCodeProbeTimeout, &cliProbe{handshake: p.probeOpenCode}), ctx.Err()
}

func (p *openCodeDriver) probeBatch(ctx context.Context) (domain.ProviderStatus, error) {
	timeout := openCodeBatchProbeTimeout
	if deadline, ok := ctx.Deadline(); ok {
		timeout = min(timeout, time.Until(deadline)*4/5)
	}
	return p.probeOne(ctx, timeout, &cliProbe{handshake: p.probeOpenCode}), ctx.Err()
}

func (p *cliBinary) probeOne(ctx context.Context, timeout time.Duration, probe *cliProbe) (out domain.ProviderStatus) {
	parent := ctx
	s := probe.status
	s.DriverSpec = p.Spec()
	p.beginExecutableProbe()
	remembered := false
	defer func() {
		if !remembered && parent.Err() == nil {
			p.forgetExecutable(s.Path)
		}
	}()
	s.Install, s.Account, s.Connectivity = domain.InstallMissing, domain.AccountUnknown, domain.ConnectivityUnchecked
	s.CheckedAt, s.Trust = time.Now().UTC(), domain.TrustedLocal
	choice := p.choice()
	path, allowNativeVersion, err := p.installation(choice)
	switch {
	case errors.Is(err, domain.Invalid):
		s.Install, s.Evidence = domain.InstallIncompatible, "无法确认可执行程序属于此提供方"
		return s
	case errors.Is(err, domain.Conflict):
		s.Install, s.Evidence = domain.InstallIncompatible, "所选可执行路径已指向其他安装"
		return s
	case err != nil:
		s.Evidence = "找不到可执行程序"
		if p.configuredPath == "" && choice.Path == "" {
			s.Evidence = "未找到可确认归属的可执行程序，可使用 --provider-path " + s.ID + "=<path> 指定绝对路径"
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
	if selected || (version == "" && allowNativeVersion) || (p.nativeCandidate != nil && p.nativeCandidate(binding)) || p.versionFromHandshake {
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
		case selected && !p.versionFromHandshake:
			version = proc.ProbeBoundNativeVersion(ctx, path, binding.current)
		case allowNativeVersion:
			version = proc.Version(ctx, s.ID, path, proc.AllowNativeVersion)
		}
	}
	s.Version = version
	if version != "" {
		s.Version = p.versionPrefix + version
	}
	binding.selection.Version = s.Version
	if !binding.current() {
		return changedExecutable
	}
	if selected && (!p.versionFromHandshake || version != "") && version != choice.Version {
		s.Evidence = "所选版本已变化或无法确认，请重新选择"
		return s
	}
	if (!p.versionFromHandshake || version != "") && !supported(version, p.minimum) {
		s.Evidence = "无法确认程序版本兼容"
		return s
	}
	if binding.fromMetadata {
		s.Install = domain.InstallPresent
	}
	defer func() {
		bindingCtx := ctx
		if probe.verifiedBeforeTimeout {
			bindingCtx = parent
		}
		if !binding.current() || (bindingCtx.Err() == nil && !binding.matchesMetadata(bindingCtx)) {
			out = changedExecutable
			return
		}
		if out.Install != domain.InstallPresent {
			return
		}
		remember := bindingCtx.Err() == nil && (binding.fromMetadata || out.Account != domain.AccountUnknown || out.ObservedCapabilities.Resume || p.versionFromHandshake)
		if remember && probe.prepareBinding != nil {
			probe.prepareBinding(parent, binding)
			if !binding.current() {
				out = changedExecutable
				return
			}
		}
		out.ExecutableIdentity = binding.identity(binding.contentSHA256)
		if remember {
			if selected && binding.fromMetadata {
				out.DiscoveredExecutableIdentity = binding.identity("")
			}
			binding.selection = out.Selection()
			binding.accountReady = out.Account == domain.AccountLoggedIn || out.Account == domain.AccountNotRequired
			p.rememberExecutable(binding)
			remembered = true
		}
	}()
	probe.handshake(ctx, path, binding, &s)
	if p.versionFromHandshake {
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
		if !supported(s.Version, p.minimum) {
			s.Install = domain.InstallIncompatible
			s.Evidence = "无法确认程序版本兼容"
			return s
		}
	}
	return s
}

func probeDirectory(s *domain.ProviderStatus) (root, dir string, ok bool) {
	root, err := os.MkdirTemp("", "agent-workspace-probe-")
	if err != nil {
		s.Evidence = "无法创建独立探测目录"
		return "", "", false
	}
	dir = filepath.Join(root, "run")
	if os.Mkdir(dir, 0700) != nil {
		_ = os.RemoveAll(root)
		return "", "", false
	}
	return root, dir, true
}

func startProbeWire(ctx context.Context, cmd *exec.Cmd, root string, binding *executableBinding, s *domain.ProviderStatus) *wire {
	cmd.Dir = root
	var launch func(domain.ProviderEvent) error
	if binding.contentSHA256 != "" {
		launch = binding.launchGate(nil)
	}
	w, err := startWire(ctx, cmd, launch)
	if err != nil {
		s.Evidence = "无法启动只读协议探测"
		return nil
	}
	return w
}

func (p *piDriver) probePi(ctx context.Context, path string, binding *executableBinding, s *domain.ProviderStatus) {
	root, dir, ok := probeDirectory(s)
	if !ok {
		return
	}
	defer os.RemoveAll(root)
	source := hostDir(p.spec.AccountSpec.HomeEnvVar, ".pi", "agent")
	profile := piProfileRevision(source)
	catalog, err := readPiCatalog(source)
	if err != nil {
		s.Evidence = "Pi 模型配置无法安全读取，请检查配置并重新检测"
		return
	}
	configured, useRPCModel := piProbeStartupModel(source)
	s.Connection.DefaultModel = configured
	manual := s.Connection.SelectedModel != (domain.ConnectionModel{})
	if manual {
		configured, useRPCModel = s.Connection.SelectedModel, false
	}
	s.Connection.Candidates = catalog.candidates(s.Connection.DefaultModel)
	var modelArgs []string
	if configured.Valid() {
		modelArgs = []string{"--provider", configured.Provider, "--model", configured.Model}
	}
	cmd, err := piProbeCommand(path, dir, source, modelArgs...)
	if err != nil {
		s.Evidence = "无法准备只读探测环境"
		return
	}
	w := startProbeWire(ctx, cmd, root, binding, s)
	if w == nil {
		return
	}
	defer w.close()
	state, err := readPiState(w)
	if err != nil {
		s.Evidence = "Pi 未返回原生会话状态"
		return
	}
	s.Install, s.MCPToolRoute = domain.InstallPresent, true
	s.Connection.ResolvedModel = state.model()
	defaultModel := configured
	if useRPCModel {
		defaultModel = s.Connection.ResolvedModel
		s.Connection.DefaultModel = defaultModel
	}
	binding.piAccount = piAccountBinding{
		model: s.Connection.ResolvedModel, defaultModel: defaultModel, source: source,
		api: state.Model.API, baseURL: state.Model.BaseURL, config: catalog.file, profile: profile,
	}
	s.Connection.ConfigRevision = binding.piAccount.revision()
	s.Connection.Candidates = catalog.candidates(s.Connection.DefaultModel, s.Connection.ResolvedModel)
	s.Models = catalog.models(s.Connection.Candidates, state)
	binding.piModels = s.Connection.Candidates
	if !binding.piAccount.current() {
		s.Evidence = piConfigChanged.Message
		return
	}
	s.Evidence = "Pi 本地 RPC 已握手，模型服务未探测"
	var history struct{ Entries []json.RawMessage }
	if data, err := piResponse(w, "get_entries", map[string]any{}); err == nil &&
		json.Unmarshal(data, &history) == nil && history.Entries != nil {
		s.ObservedCapabilities.Resume = true
	}
	if s.Connection.ResolvedModel.Valid() && (useRPCModel || s.Connection.ResolvedModel == configured) {
		if !binding.current() {
			return
		}
		account := probePiAccount(ctx, path, dir, source, s.Connection.ResolvedModel, false)
		if manual || useRPCModel || account == domain.AccountLoggedIn {
			s.Account = account
		}
	} else if manual {
		s.Evidence = "Pi 未确认手动选择的厂商和模型"
	}
	switch s.Account {
	case domain.AccountLoggedIn:
		s.Connection.AccountProvider = s.Connection.ResolvedModel.Provider
		s.Evidence = "Pi 本地 RPC 已握手，当前模型的凭据就绪，模型服务未探测"
	case domain.AccountLoggedOut:
		s.Evidence = "Pi 本地 RPC 已握手，当前模型未配置凭据"
	}
}

func (probe *cliProbe) probeCodex(ctx context.Context, path string, binding *executableBinding, s *domain.ProviderStatus) {
	root, dir, ok := probeDirectory(s)
	if !ok {
		return
	}
	defer os.RemoveAll(root)
	req := domain.RunRequest{ProviderID: s.ID, SessionID: "probe", CWD: root}
	cmd, err := codexCommand(path, dir, root, req)
	if err != nil {
		s.Evidence = "无法准备只读探测环境"
		return
	}
	cmd.Env = append(cmd.Env, "TMPDIR="+dir)
	w := startProbeWire(ctx, cmd, root, binding, s)
	if w == nil {
		return
	}
	defer w.close()
	c := codexProtocol{w: w}
	if err := c.initialize(); err != nil {
		s.Evidence = "Codex 未返回有效握手"
		return
	}
	s.Install, s.MCPToolRoute = domain.InstallPresent, true
	s.Models = codexModels()
	s.Evidence = "Codex 本地 App Server 已握手，模型服务未探测"
	s.Account = codexLoginState(&c)
	if s.Account != domain.AccountUnknown && ctx.Err() == nil {
		probe.verifiedBeforeTimeout = true
	}
	capabilityCtx, cancelCapabilities := context.WithTimeout(ctx, codexOptionalProbeTimeout)
	defer cancelCapabilities()
	w.ctx = capabilityCtx
	if data, err := c.call("thread/list", map[string]any{"limit": 1}, nil); err == nil {
		var result struct{ Data []json.RawMessage }
		if json.Unmarshal(data, &result) == nil && result.Data != nil {
			s.ObservedCapabilities.Resume = true
		}
	}
	if s.ObservedCapabilities.Resume {
		s.ObservedCapabilities.AppendInput = probeCodexSteer(&c)
		binding.codexSteer = s.ObservedCapabilities.AppendInput
	}
}

func piProbeStartupModel(source string) (configured domain.ConnectionModel, useRPCModel bool) {
	_, authErr := os.Lstat(filepath.Join(source, "auth.json"))
	data, err := os.ReadFile(filepath.Join(source, "settings.json"))
	var settings struct {
		DefaultProvider, DefaultModel string
		EnabledModels                 []string
	}
	if err != nil || json.Unmarshal(bytes.TrimPrefix(data, []byte("\ufeff")), &settings) != nil || len(settings.EnabledModels) != 0 {
		return domain.ConnectionModel{}, os.IsNotExist(authErr)
	}
	configured = domain.ConnectionModel{Provider: settings.DefaultProvider, Model: settings.DefaultModel}
	return configured, !configured.Valid() && os.IsNotExist(authErr)
}

func (b *executableBinding) resolvePiModelReference(ctx context.Context, ref string) (domain.ConnectionModel, error) {
	if err := b.check(); err != nil {
		return domain.ConnectionModel{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	dir, err := os.MkdirTemp("", "agent-workspace-probe-")
	if err != nil {
		return domain.ConnectionModel{}, err
	}
	defer os.RemoveAll(dir)
	args := []string{"--model", ref}
	if model := b.qualifiedPiModel(ref); model.Valid() {
		args = []string{"--provider", model.Provider, "--model", model.Model}
	}
	if ref == "" {
		args = nil
	}
	cmd, err := piProbeCommand(b.selection.Path, dir, b.piAccount.source, args...)
	if err != nil {
		return domain.ConnectionModel{}, err
	}
	if b.piAccount.named {
		cmd.Env = namedPiProbeEnvironment(filepath.Join(dir, "pi-home"), dir)
	}
	cmd.Dir = dir
	w, err := startWire(ctx, cmd, b.launchGate(nil))
	if err != nil {
		return domain.ConnectionModel{}, err
	}
	defer w.close()
	state, err := readPiState(w)
	if err != nil {
		return domain.ConnectionModel{}, err
	}
	return state.model(), b.check()
}

func piProbeCommand(path, dir, source string, modelArgs ...string) (*exec.Cmd, error) {
	home := filepath.Join(dir, "pi-home")
	if err := os.Mkdir(home, 0700); err != nil {
		return nil, err
	}
	if err := linkProfileFiles(source, home, "settings.json", "models.json"); err != nil {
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

func probePiAccount(ctx context.Context, path, dir, source string, model domain.ConnectionModel, named bool) domain.AccountState {
	isolated := piProbeIsolatedCommand(path, []string{"auth", "check", "--provider", model.Provider, "--model", model.Model, "--json", "--no-refresh"}, dir, source)
	cmd := exec.CommandContext(ctx, isolated.Path, isolated.Args[1:]...)
	if named {
		cmd.Env = namedPiProbeEnvironment(source, dir)
	} else {
		cmd.Env = piProbeEnvironment(source, dir)
	}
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
