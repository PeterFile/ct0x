package provider

import (
	"context"
	"os"
	"path/filepath"

	"agentworkspace/internal/domain"
)

func (p *Provider) prepareProtectedModel(ctx context.Context, checkLogin bool) (_ routeLaunch, err error) {
	host, err := p.messageRouteHost(ctx)
	if err != nil {
		return routeLaunch{}, err
	}
	if !codexNativeReadiness(host.executable.version(), host.executable.selection.Path).Ready {
		return routeLaunch{}, domain.Unavailable
	}
	root, err := os.MkdirTemp("/tmp", "aw-route-")
	if err != nil {
		return routeLaunch{}, err
	}
	var egress *nativeModelEgress
	cleanup := func() {
		if egress != nil {
			_ = egress.Close()
		}
		_ = os.RemoveAll(root)
	}
	defer func() {
		if err != nil {
			cleanup()
		}
	}()
	spec := nativeCodexControlSpec{
		Profile: filepath.Join(root, "profile"), ProjectDir: filepath.Join(root, "empty"), AuthPath: host.auth,
		ConfigPath: filepath.Join(root, "config.toml"), EnvironmentsPath: filepath.Join(root, "environments.toml"),
		ModelOnly: true,
	}
	for _, dir := range []string{spec.Profile, spec.ProjectDir} {
		if err := os.Mkdir(dir, 0700); err != nil {
			return routeLaunch{}, err
		}
	}
	if err := os.WriteFile(spec.ConfigPath, []byte(routeControlConfig), 0600); err != nil {
		return routeLaunch{}, err
	}
	if err := os.WriteFile(spec.EnvironmentsPath, []byte(routeControlEnvironments), 0600); err != nil {
		return routeLaunch{}, err
	}

	path := host.executable.selection.Path
	if checkLogin {
		login, err := nativeCodexControlCommand(path, []string{"login", "status"}, spec)
		if err != nil {
			return routeLaunch{}, err
		}
		if err := checkRouteLogin(ctx, login); err != nil {
			return routeLaunch{}, err
		}
	}
	if !host.current() {
		return routeLaunch{}, domain.Unavailable
	}
	egress, err = newScopedNativeModelEgress(ctx, root, nativeChatGPTOnly)
	if err != nil {
		return routeLaunch{}, err
	}
	spec.EgressSocket = egress.SocketPath
	cmd, err := nativeCodexControlCommand(path, []string{"app-server", "--strict-config", "--listen", "stdio://"}, spec)
	if err != nil {
		return routeLaunch{}, err
	}
	return routeLaunch{command: cmd, dir: spec.ProjectDir, current: host.current, cleanup: cleanup}, nil
}
