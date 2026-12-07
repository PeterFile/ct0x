package provider

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"agentworkspace/internal/domain"
)

func prepareOrdinaryCodex(ctx context.Context, binding *executableBinding, dir string, req domain.RunRequest) (*ordinaryCodexLaunch, error) {
	if os.Getenv("CODEX_ACCESS_TOKEN") != "" {
		return nil, domain.Problem{Code: domain.Unavailable, Message: "普通 Codex 内核沙箱需要原 CLI 的只读认证文件"}
	}
	launch, err := prepareLinuxOrdinaryCodex(ctx, binding, dir, req, nativeCodexOptions{})
	if err != nil {
		return nil, errors.Join(ordinaryCodexUnavailable, err)
	}
	return launch, nil
}

func prepareLinuxOrdinaryCodex(ctx context.Context, binding *executableBinding, dir string, req domain.RunRequest,
	options nativeCodexOptions) (_ *ordinaryCodexLaunch, err error) {
	if binding == nil || len(binding.files) == 0 || !binding.selection.Bound() || !binding.current() {
		return nil, executableChanged
	}
	if readiness := linuxCodexKernelReadiness(); !readiness.Ready {
		return nil, domain.Problem{Code: domain.Unavailable, Message: readiness.Reason}
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	source := filepath.Join(hostDir("CODEX_HOME", ".codex"), "auth.json")
	auth, err := filepath.EvalSymlinks(source)
	if err != nil {
		return nil, domain.Problem{Code: domain.Unavailable, Message: "找不到 Codex 的只读认证文件，请通过原 CLI 登录"}
	}
	authIdentity, err := routeAuthIdentity(auth)
	if err != nil {
		return nil, err
	}
	home := codexHome(dir, req.SessionID)
	cwd := filepath.Join(filepath.Dir(home), "cwd-"+filepath.Base(home))
	spec := nativeCodexControlSpec{
		Profile: home, ProjectDir: cwd, AuthPath: auth, ModelOnly: true,
		ConfigPath: filepath.Join(dir, "config.toml"), EnvironmentsPath: filepath.Join(dir, "environments.toml"),
		Session: &nativeControlSession{ExecutableFingerprint: binding.files[0].fingerprint(), AuthFingerprint: authIdentity.fingerprint()},
	}
	for _, path := range []string{home, cwd} {
		if err := os.MkdirAll(path, 0700); err != nil {
			return nil, err
		}
	}

	var modelProxy *nativeModelEgress
	var mcpBridge *nativeControlMCPBridge
	closeLaunch := func(stopped bool) error {
		var err error
		if modelProxy != nil {
			err = modelProxy.Close()
		}
		if mcpBridge != nil {
			err = errors.Join(err, mcpBridge.Close())
		}
		if stopped {
			return errors.Join(err, os.RemoveAll(dir))
		}
		if removeErr := os.Remove(spec.ConfigPath); !os.IsNotExist(removeErr) {
			err = errors.Join(err, removeErr)
		}
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, closeLaunch(true))
		}
	}()
	egress := options.egress
	if egress == nil {
		egress = func(ctx context.Context, stage string) (*nativeModelEgress, error) {
			return newScopedNativeModelEgress(ctx, stage, nativeChatGPTAndAPI)
		}
	}
	modelProxy, err = egress(ctx, dir)
	if err != nil {
		return nil, err
	}
	spec.EgressSocket = modelProxy.SocketPath
	if len(options.modelCA) != 0 {
		if options.egress == nil {
			return nil, domain.Invalid
		}
		spec.FixtureCA = filepath.Join(dir, "fixture-ca.pem")
		if err := os.WriteFile(spec.FixtureCA, options.modelCA, 0400); err != nil {
			return nil, err
		}
	}
	var config string
	if req.MCPURL != "" {
		mcp := req
		mcp.MCPURL, err = nativeControlMCPURL(req.MCPURL)
		if err != nil || req.MCPToken == "" {
			return nil, domain.Invalid
		}
		spec.MCPSocket = filepath.Join(dir, "member.sock")
		mcpBridge, err = startNativeControlSessionMCPBridge(ctx, spec.MCPSocket, req.MCPURL, req.MCPToken)
		if err != nil {
			return nil, err
		}
		config = codexMCPConfig(mcp)
	}
	if err := os.WriteFile(spec.ConfigPath, []byte(config), 0400); err != nil {
		return nil, err
	}
	if err := os.WriteFile(spec.EnvironmentsPath, []byte(routeControlEnvironments), 0400); err != nil {
		return nil, err
	}
	args := []string{"-c", "check_for_update_on_startup=false", "-c", "features.respect_system_proxy=false", "-c", "features.system_proxy_fallback=false"}
	args = append(args, codexAppServerArgs(req)...)
	cmd, err := nativeCodexControlCommand(binding.selection.Path, append(args, "--strict-config"), spec)
	if err != nil {
		return nil, err
	}
	cmd.Dir = cwd
	current := func() bool {
		pinned, err := filepath.EvalSymlinks(source)
		if err != nil || pinned != auth || !binding.current() {
			return false
		}
		identity, err := routeAuthIdentity(auth)
		return err == nil && identity == authIdentity
	}
	return &ordinaryCodexLaunch{command: cmd, current: current, close: closeLaunch}, nil
}
