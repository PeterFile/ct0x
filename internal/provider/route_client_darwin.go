package provider

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"agentworkspace/internal/domain"
)

const routeSandbox = "/usr/bin/sandbox-exec"

const routeControlConfig = `cli_auth_credentials_store = "file"
web_search = "disabled"
model_reasoning_effort = "low"
analytics.enabled = false
notify = []
project_doc_max_bytes = 0

[features]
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

type routeControl struct {
	dir, home, cwd, tmp, profile, auth, alias string
	executable                                *executableBinding
}

func (p *Provider) prepareMessageRoute(ctx context.Context) (routeLaunch, error) {
	choice := p.choice("codex")
	path, _, err := p.installation("codex", choice)
	if err != nil || ctx.Err() != nil {
		return routeLaunch{}, domain.Unavailable
	}
	binding := inspectExecutable("codex", path)
	if choice.Path != "" {
		binding, _ = p.observedExecutable("codex")
		if binding == nil || binding.selection.Path != path || binding.contentSHA256 != choice.ContentSHA256 ||
			binding.version() != choice.Version {
			return routeLaunch{}, domain.Unavailable
		}
	}
	if binding == nil || binding.version() != messageRouteVersion || !binding.current() {
		return routeLaunch{}, domain.Unavailable
	}

	source := filepath.Join(hostDir("CODEX_HOME", ".codex"), "auth.json")
	auth, err := filepath.EvalSymlinks(source)
	if err != nil {
		return routeLaunch{}, domain.Unavailable
	}
	identity, err := routeAuthIdentity(auth)
	if err != nil {
		return routeLaunch{}, err
	}
	current := func() bool {
		pinned, err := filepath.EvalSymlinks(source)
		if err != nil || pinned != auth || p.choice("codex") != choice || !binding.current() {
			return false
		}
		state, err := routeAuthIdentity(auth)
		return err == nil && state == identity
	}
	dir, err := os.MkdirTemp("/private/tmp", "agent-workspace-route-")
	if err != nil {
		return routeLaunch{}, err
	}
	remove := func() { _ = os.RemoveAll(dir) }
	control := routeControl{
		dir: dir, home: filepath.Join(dir, "home"), cwd: filepath.Join(dir, "cwd"), tmp: filepath.Join(dir, "tmp"),
		profile: filepath.Join(dir, "codex"), auth: auth, alias: filepath.Join(dir, "codex", "auth.json"),
		executable: binding,
	}
	if err := control.prepare(); err != nil {
		remove()
		return routeLaunch{}, err
	}
	if err := control.checkLogin(ctx); err != nil || !current() {
		remove()
		return routeLaunch{}, domain.Unavailable
	}
	proxy, err := startMessageRouteProxy(ctx)
	if err != nil {
		remove()
		return routeLaunch{}, err
	}
	clean := func() {
		proxy.close()
		remove()
	}
	cmd, err := control.command(ctx, proxy.address, "app-server", "--strict-config", "--listen", "stdio://")
	if err != nil {
		clean()
		return routeLaunch{}, err
	}
	return routeLaunch{command: cmd, dir: control.cwd, current: current, cleanup: clean}, nil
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

func (c routeControl) prepare() error {
	for _, dir := range []string{c.home, c.cwd, c.tmp, c.profile} {
		if err := os.Mkdir(dir, 0700); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(c.profile, "config.toml"), []byte(routeControlConfig), 0600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(c.profile, "environments.toml"),
		[]byte("default = \"none\"\ninclude_local = false\n"), 0600); err != nil {
		return err
	}
	return os.Symlink(c.auth, c.alias)
}

func (c routeControl) command(ctx context.Context, proxy string, args ...string) (*exec.Cmd, error) {
	name := "offline.sb"
	if proxy != "" {
		name = "model.sb"
	}
	profile := filepath.Join(c.dir, name)
	if err := os.WriteFile(profile, []byte(c.sandboxProfile(proxy)), 0600); err != nil {
		return nil, err
	}
	path := c.executable.selection.Path
	command := append([]string{"-f", profile, path}, args...)
	var cmd *exec.Cmd
	if proxy == "" {
		cmd = exec.CommandContext(ctx, routeSandbox, command...)
	} else {
		cmd = exec.Command(routeSandbox, command...)
	}
	cmd.Dir = c.cwd
	cmd.Env = []string{
		"HOME=" + c.home, "CODEX_HOME=" + c.profile, "TMPDIR=" + c.tmp, "PATH=/usr/bin:/bin", "LC_ALL=C",
		"DO_NOT_TRACK=1", "CODEX_REFRESH_TOKEN_URL_OVERRIDE=https://127.0.0.1:1/unavailable",
		"CODEX_REVOKE_TOKEN_URL_OVERRIDE=https://127.0.0.1:1/unavailable",
	}
	if proxy != "" {
		url := "http://" + proxy
		cmd.Env = append(cmd.Env, "HTTPS_PROXY="+url, "HTTP_PROXY="+url,
			"https_proxy="+url, "http_proxy="+url, "NO_PROXY=127.0.0.1,localhost")
	}
	return cmd, nil
}

func (c routeControl) sandboxProfile(proxy string) string {
	literal := func(path string) string { return "(literal " + strconv.Quote(path) + ")" }
	subpath := func(path string) string { return "(subpath " + strconv.Quote(path) + ")" }
	var policy strings.Builder
	path := c.executable.selection.Path
	policy.WriteString("(version 1)\n(allow default)\n(deny network*)\n(deny file-read*)\n(allow file-read*")
	for _, system := range []string{"/System", "/usr/lib", "/usr/bin", "/bin", "/Library/Apple/System/Library", "/private/etc", "/etc", "/dev", c.dir} {
		policy.WriteByte(' ')
		policy.WriteString(subpath(system))
	}
	for _, file := range c.executable.files {
		policy.WriteByte(' ')
		policy.WriteString(literal(file.path))
	}
	for _, root := range []string{path, c.dir, c.auth} {
		for parent := filepath.Dir(root); ; parent = filepath.Dir(parent) {
			policy.WriteByte(' ')
			policy.WriteString(literal(parent))
			if parent == "/" {
				break
			}
		}
	}
	fmt.Fprintf(&policy, " %s %s)\n(deny file-write*)\n(allow file-write* %s %s)\n(deny file-write* %s %s)\n(deny process-exec)\n(allow process-exec %s)\n",
		literal(c.auth), literal("/tmp"), subpath(c.dir), literal("/dev/null"), literal(c.alias), literal(c.auth), literal(path))
	if proxy != "" {
		port := strings.TrimPrefix(proxy, "127.0.0.1:")
		fmt.Fprintf(&policy, "(allow network-outbound (remote ip %s))\n", strconv.Quote("localhost:"+port))
	}
	return policy.String()
}

func (c routeControl) checkLogin(ctx context.Context) error {
	cmd, err := c.command(ctx, "", "-c", `cli_auth_credentials_store="file"`, "login", "status")
	if err != nil {
		return err
	}
	var status boundedLoginResult
	cmd.Stdout, cmd.Stderr = io.Discard, &status
	if err := cmd.Run(); err != nil || !bytes.Contains(status.text.Bytes(), []byte("Logged in using ChatGPT")) {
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
