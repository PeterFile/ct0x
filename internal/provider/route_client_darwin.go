package provider

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"agentworkspace/internal/domain"
)

const routeSandbox = "/usr/bin/sandbox-exec"

type routeControl struct {
	dir, home, cwd, tmp, profile, auth, alias string
	executable                                *executableBinding
}

func (p *Provider) prepareProtectedModel(ctx context.Context, checkLogin bool) (routeLaunch, error) {
	host, err := p.messageRouteHost(ctx)
	if err != nil {
		return routeLaunch{}, err
	}
	dir, err := os.MkdirTemp("/private/tmp", "agent-workspace-route-")
	if err != nil {
		return routeLaunch{}, err
	}
	remove := func() { _ = os.RemoveAll(dir) }
	control := routeControl{
		dir: dir, home: filepath.Join(dir, "home"), cwd: filepath.Join(dir, "cwd"), tmp: filepath.Join(dir, "tmp"),
		profile: filepath.Join(dir, "codex"), auth: host.auth, alias: filepath.Join(dir, "codex", "auth.json"),
		executable: host.executable,
	}
	if err := control.prepare(); err != nil {
		remove()
		return routeLaunch{}, err
	}
	if (checkLogin && control.checkLogin(ctx) != nil) || !host.current() {
		remove()
		return routeLaunch{}, domain.Unavailable
	}
	proxy, err := startDarwinModelEgress(ctx, control.proxyCAPath(), nil, nativeChatGPTOnly, nativeModelDialer())
	if err != nil {
		remove()
		return routeLaunch{}, err
	}
	clean := func() {
		_ = proxy.Close()
		remove()
	}
	cmd, err := control.command(ctx, proxy.listener.Addr().String(), "app-server", "--strict-config", "--listen", "stdio://")
	if err != nil {
		clean()
		return routeLaunch{}, err
	}
	return routeLaunch{command: cmd, dir: control.cwd, current: host.current, cleanup: clean}, nil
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
		[]byte(routeControlEnvironments), 0600); err != nil {
		return err
	}
	return os.Symlink(c.auth, c.alias)
}

func (c routeControl) proxyCAPath() string {
	return filepath.Join(c.dir, "proxy-ca.pem")
}

func (c routeControl) command(ctx context.Context, proxy string, args ...string) (*exec.Cmd, error) {
	name := "offline.sb"
	if proxy != "" {
		endpoint, err := netip.ParseAddrPort(proxy)
		if err != nil || endpoint.Addr() != netip.AddrFrom4([4]byte{127, 0, 0, 1}) || endpoint.Port() == 0 {
			return nil, domain.PreconditionFailed
		}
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
		cmd.Env = append(cmd.Env, "HTTPS_PROXY=https://"+proxy, "CODEX_CA_CERTIFICATE="+c.proxyCAPath(),
			"NO_PROXY=127.0.0.1,localhost")
	}
	return cmd, nil
}

func (c routeControl) sandboxProfile(proxy string) string {
	literal := func(path string) string { return "(literal " + strconv.Quote(path) + ")" }
	subpath := func(path string) string { return "(subpath " + strconv.Quote(path) + ")" }
	var policy strings.Builder
	path := c.executable.selection.Path
	policy.WriteString("(version 1)\n(allow default)\n(deny network*)\n")
	policy.WriteString("(deny mach-lookup mach-register appleevent-send job-creation)\n")
	policy.WriteString("(deny user-preference-read user-preference-write)\n")
	policy.WriteString("(allow mach-lookup (global-name \"com.apple.cfprefsd.daemon\") " +
		"(global-name \"com.apple.cfprefsd.agent\") (local-name \"com.apple.cfprefsd.agent\"))\n")
	policy.WriteString("(allow user-preference-read (preference-domain \"com.openai.codex\"))\n")
	policy.WriteString("(deny file-read*)\n(allow file-read*")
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
	fmt.Fprintf(&policy, " %s %s)\n(deny file-write*)\n(allow file-write* %s %s)\n(deny file-write* %s %s %s)\n(deny process-exec)\n(allow process-exec %s)\n",
		literal(c.auth), literal("/tmp"), subpath(c.dir), literal("/dev/null"), literal(c.alias), literal(c.auth), literal(c.proxyCAPath()), literal(path))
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
	return checkRouteLogin(ctx, cmd)
}
