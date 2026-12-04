package provider

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"

	"agentworkspace/internal/domain"
	"golang.org/x/sys/unix"
)

const routeControlConfig = `cli_auth_credentials_store = "file"
web_search = "disabled"
model_reasoning_effort = "low"
analytics.enabled = false
notify = []
project_doc_max_bytes = 0

[features]
apps = false
respect_system_proxy = false
system_proxy_fallback = false
shell_tool = false
browser_use = false
browser_use_external = false
in_app_browser = false
plugins = false
hooks = false
skill_search = false
`

const routeControlEnvironments = "default = \"none\"\ninclude_local = false\n"

type routeHost struct {
	executable *executableBinding
	auth       string
	current    func() bool
}

func (p *Provider) messageRouteHost(ctx context.Context) (routeHost, error) {
	choice := p.choice("codex")
	path, _, err := p.installation("codex", choice)
	if err != nil || ctx.Err() != nil {
		return routeHost{}, domain.Unavailable
	}
	binding := inspectExecutable("codex", path)
	if choice.Path != "" {
		binding, _ = p.observedExecutable("codex")
		if binding == nil || binding.selection.Path != path || binding.contentSHA256 != choice.ContentSHA256 ||
			binding.version() != choice.Version {
			return routeHost{}, domain.Unavailable
		}
	}
	if binding == nil || binding.version() != messageRouteVersion || !binding.current() {
		return routeHost{}, domain.Unavailable
	}

	source := filepath.Join(hostDir("CODEX_HOME", ".codex"), "auth.json")
	auth, err := filepath.EvalSymlinks(source)
	if err != nil {
		return routeHost{}, domain.Unavailable
	}
	identity, err := routeAuthIdentity(auth)
	if err != nil {
		return routeHost{}, err
	}
	current := func() bool {
		pinned, err := filepath.EvalSymlinks(source)
		if err != nil || pinned != auth || p.choice("codex") != choice || !binding.current() {
			return false
		}
		state, err := routeAuthIdentity(auth)
		return err == nil && state == identity
	}
	return routeHost{executable: binding, auth: auth, current: current}, nil
}

func routeAuthIdentity(path string) (executableFile, error) {
	var stat unix.Stat_t
	if err := unix.Stat(path, &stat); err != nil {
		return executableFile{}, err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || int(stat.Uid) != os.Getuid() {
		return executableFile{}, domain.Unavailable
	}
	return executableFileFromStat(path, stat), nil
}

func checkRouteLogin(ctx context.Context, command *exec.Cmd) error {
	var status boundedLoginResult
	command.Stdout, command.Stderr = io.Discard, &status
	if err := command.Start(); err != nil {
		return domain.Unavailable
	}
	stop := context.AfterFunc(ctx, func() { _ = command.Process.Kill() })
	defer stop()
	if err := command.Wait(); err != nil || ctx.Err() != nil ||
		!bytes.Contains(status.text.Bytes(), []byte("Logged in using ChatGPT")) {
		return domain.Unavailable
	}
	return nil
}

type boundedLoginResult struct{ text bytes.Buffer }

func (r *boundedLoginResult) Write(data []byte) (int, error) {
	if left := 1024 - r.text.Len(); left > 0 {
		_, _ = r.text.Write(data[:min(left, len(data))])
	}
	return len(data), nil
}
