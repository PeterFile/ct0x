package provider

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"

	"agentworkspace/internal/domain"
)

type darwinOrdinaryCodexOptions struct {
	dial    nativeModelDial
	modelCA []byte
}

func prepareOrdinaryCodex(ctx context.Context, binding *executableBinding, dir string, req domain.RunRequest) (*ordinaryCodexLaunch, error) {
	if os.Getenv("CODEX_ACCESS_TOKEN") != "" {
		return nil, domain.Problem{Code: domain.Unavailable, Message: "普通 Codex 内核沙箱需要原 CLI 的只读认证文件"}
	}
	launch, err := prepareDarwinOrdinaryCodex(ctx, binding, dir, req, darwinOrdinaryCodexOptions{})
	if err != nil {
		return nil, errors.Join(ordinaryCodexUnavailable, err)
	}
	return launch, nil
}

func prepareDarwinOrdinaryCodex(ctx context.Context, binding *executableBinding, dir string, req domain.RunRequest,
	options darwinOrdinaryCodexOptions) (_ *ordinaryCodexLaunch, err error) {
	if binding == nil || len(binding.files) == 0 || !binding.selection.Bound() || !binding.current() {
		return nil, executableChanged
	}
	if !offlineSandboxAvailable() {
		return nil, domain.Problem{Code: domain.Unavailable, Message: "找不到 macOS Seatbelt 启动器"}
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
	tmp := filepath.Join(dir, "tmp")
	for _, path := range []string{home, cwd, tmp} {
		if err := os.MkdirAll(path, 0700); err != nil {
			return nil, err
		}
	}
	home = canonicalPath(home)
	cwd = canonicalPath(cwd)
	tmp = canonicalPath(tmp)
	if darwinPathsOverlap(dir, cwd) || darwinPathsOverlap(dir, home) || darwinPathsOverlap(home, auth) {
		return nil, domain.PreconditionFailed
	}

	var modelProxy *nativeModelEgress
	var mcpServer *http.Server
	configPath := filepath.Join(dir, "config.toml")
	envPath := filepath.Join(dir, "environments.toml")
	authLink := filepath.Join(home, "auth.json")
	configLink := filepath.Join(home, "config.toml")
	envLink := filepath.Join(home, "environments.toml")
	closeLaunch := func(stopped bool) error {
		var closeErr error
		if modelProxy != nil {
			closeErr = modelProxy.Close()
		}
		if mcpServer != nil {
			closeErr = errors.Join(closeErr, mcpServer.Close())
		}
		unlinkOwned := func(link, expected string) {
			if target, readErr := os.Readlink(link); readErr == nil && target == expected {
				if remErr := os.Remove(link); remErr != nil && !os.IsNotExist(remErr) {
					closeErr = errors.Join(closeErr, remErr)
				}
			}
		}
		unlinkOwned(configLink, configPath)
		unlinkOwned(envLink, envPath)
		if stopped {
			return errors.Join(closeErr, os.RemoveAll(dir))
		}
		if remErr := os.Remove(configPath); remErr != nil && !os.IsNotExist(remErr) {
			closeErr = errors.Join(closeErr, remErr)
		}
		return closeErr
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, closeLaunch(true))
		}
	}()

	caPath := filepath.Join(dir, "model-ca.pem")
	dial := options.dial
	if dial == nil {
		dial = nativeModelDialer()
	}
	modelProxy, err = startDarwinModelEgress(ctx, caPath, options.modelCA, nativeChatGPTAndAPI, dial)
	if err != nil {
		return nil, err
	}
	proxyAddress := modelProxy.listener.Addr().String()
	loopback := []string{proxyAddress}

	var config string
	if req.MCPURL != "" {
		if req.MCPToken == "" {
			return nil, domain.Invalid
		}
		server, endpoint, mcpErr := startDarwinMCPBridge(ctx, req.MCPURL, req.MCPToken)
		if mcpErr != nil {
			return nil, mcpErr
		}
		mcpServer = server
		mcp := req
		mcp.MCPURL = endpoint.String()
		config = codexMCPConfig(mcp)
		loopback = append(loopback, endpoint.Host)
	}
	if err := os.WriteFile(configPath, []byte(config), 0400); err != nil {
		return nil, err
	}
	if err := os.WriteFile(envPath, []byte(routeControlEnvironments), 0400); err != nil {
		return nil, err
	}
	if err := darwinCodexLink(auth, authLink); err != nil {
		return nil, err
	}
	if err := darwinOrdinaryStageLink(dir, home, "config.toml", configPath); err != nil {
		return nil, err
	}
	if err := darwinOrdinaryStageLink(dir, home, "environments.toml", envPath); err != nil {
		return nil, err
	}

	execFiles := []string{binding.selection.Path}
	if canonical := canonicalPath(binding.selection.Path); canonical != binding.selection.Path {
		execFiles = append(execFiles, canonical)
	}
	readFiles := append([]string{auth}, execFiles...)
	for _, file := range binding.files {
		readFiles = append(readFiles, file.path)
	}
	policyPath := filepath.Join(dir, "ordinary.sb")
	profile := darwinNativeProfile{
		readTrees:          []string{dir, home, cwd, tmp},
		readFiles:          readFiles,
		writeTrees:         []string{home, cwd, tmp},
		denyWrites:         []string{auth, authLink, configLink, configPath, envLink, envPath, caPath, policyPath},
		execFiles:          execFiles,
		loopback:           loopback,
		managedPreferences: true,
	}
	args := []string{"-c", "check_for_update_on_startup=false", "-c", "features.respect_system_proxy=false", "-c", "features.system_proxy_fallback=false"}
	args = append(args, codexAppServerArgs(req)...)
	args = append(args, "--strict-config")
	env := []string{
		"PATH=/usr/bin:/bin", "LC_ALL=C", "HOME=" + home, "CODEX_HOME=" + home, "TMPDIR=" + tmp,
		"DO_NOT_TRACK=1",
		"CODEX_CA_CERTIFICATE=" + caPath,
		"HTTPS_PROXY=https://" + proxyAddress,
		"NO_PROXY=127.0.0.1,localhost",
		"CODEX_REFRESH_TOKEN_URL_OVERRIDE=https://127.0.0.1:1/unavailable",
		"CODEX_REVOKE_TOKEN_URL_OVERRIDE=https://127.0.0.1:1/unavailable",
	}
	cmd, err := profile.sandboxedCommand(policyPath, binding.selection.Path, cwd, env, args)
	if err != nil {
		return nil, err
	}
	current := func() bool {
		pinned, evalErr := filepath.EvalSymlinks(source)
		if evalErr != nil || pinned != auth || !binding.current() {
			return false
		}
		identity, idErr := routeAuthIdentity(auth)
		return idErr == nil && identity == authIdentity
	}
	return &ordinaryCodexLaunch{command: cmd, current: current, close: closeLaunch}, nil
}

func darwinOrdinaryStageLink(dir, profile, name, target string) error {
	link := filepath.Join(profile, name)
	prior, err := os.Readlink(link)
	if err == nil {
		if !filepath.IsAbs(prior) || filepath.Clean(prior) != prior || filepath.Base(prior) != name ||
			filepath.Dir(filepath.Dir(prior)) != filepath.Dir(dir) {
			return protocolError
		}
		if err := os.Remove(link); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return protocolError
	}
	return darwinCodexLink(target, link)
}
