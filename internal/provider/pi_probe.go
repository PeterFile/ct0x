package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/proc"
)

func (p *piDriver) probePi(ctx context.Context, _ string, binding *executableBinding, s *domain.ProviderStatus) {
	pi := &piBinding{}
	binding.driver = pi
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
	cmd, err := piProbeCommand(binding, dir, source, modelArgs...)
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
	s.ObservedCapabilities.AppendInput = state.canSteer()
	s.Connection.ResolvedModel = state.model()
	defaultModel := configured
	if useRPCModel {
		defaultModel = s.Connection.ResolvedModel
		s.Connection.DefaultModel = defaultModel
	}
	pi.account = piAccountBinding{
		model: s.Connection.ResolvedModel, defaultModel: defaultModel, source: source,
		api: state.Model.API, baseURL: state.Model.BaseURL, config: catalog.file, profile: profile,
	}
	s.Connection.ConfigRevision = pi.account.revision()
	s.Connection.Candidates = catalog.candidates(s.Connection.DefaultModel, s.Connection.ResolvedModel)
	s.Models = catalog.models(s.Connection.Candidates, state)
	pi.models = slices.Clone(s.Connection.Candidates)
	if !pi.account.current() {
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
		account := probePiAccount(ctx, binding, dir, source, s.Connection.ResolvedModel, false)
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
	pi := b.pi()
	if model := pi.qualifiedModel(ref); model.Valid() {
		args = []string{"--provider", model.Provider, "--model", model.Model}
	}
	if ref == "" {
		args = nil
	}
	account := pi.account
	cmd, err := piProbeCommand(b, dir, account.source, args...)
	if err != nil {
		return domain.ConnectionModel{}, err
	}
	if account.named {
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

func piProbeCommand(binding *executableBinding, dir, source string, modelArgs ...string) (*exec.Cmd, error) {
	home := filepath.Join(dir, "pi-home")
	if err := os.Mkdir(home, 0700); err != nil {
		return nil, err
	}
	if err := linkProfileFiles(source, home, "settings.json", "models.json"); err != nil {
		return nil, err
	}
	args := []string{"--mode", "rpc", "--offline", "--no-approve", "--no-session", "--no-context-files", "--no-skills",
		"--no-prompt-templates", "--no-themes", "--no-extensions", "--no-tools", "--no-mcp"}
	cmd := piProbeIsolatedCommand(binding, append(args, modelArgs...), dir, source)
	cmd.Env = piProbeEnvironment(home, dir)
	return cmd, nil
}

func piProbeEnvironment(home, dir string) []string {
	return append(os.Environ(), "PATH="+proc.UserPath(), "PI_CODING_AGENT_DIR="+home, "PI_OFFLINE=1", "TMPDIR="+dir,
		"AW_MEMBER_MCP_URL=", "AW_MEMBER_MCP_TOKEN=", "AW_MEMBER_MCP_BINDING_FILE=", "AW_PRIVATE_MOUNT_SOURCE=", "AW_PRIVATE_MOUNT_TARGET=")
}

func probePiAccount(ctx context.Context, binding *executableBinding, dir, source string, model domain.ConnectionModel, named bool) domain.AccountState {
	isolated := piProbeIsolatedCommand(binding, []string{"auth", "check", "--provider", model.Provider, "--model", model.Model, "--json", "--no-refresh"}, dir, source)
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
