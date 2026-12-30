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
	browser                                   bool
	dir, home, cwd, tmp, profile, auth, alias string
	executable                                *executableBinding
}

func prepareProtectedHost(ctx context.Context, host routeHost) (routeLaunch, error) {
	dir, err := os.MkdirTemp("/private/tmp", "agent-workspace-route-")
	if err != nil {
		return routeLaunch{}, err
	}
	remove := func() { _ = os.RemoveAll(dir) }
	control := routeControl{
		dir: dir, home: filepath.Join(dir, "home"), cwd: filepath.Join(dir, "cwd"), tmp: filepath.Join(dir, "tmp"),
		profile: filepath.Join(dir, "codex"), auth: host.auth, alias: filepath.Join(dir, "codex", "auth.json"),
		browser: host.browserModel != "", executable: host.executable,
	}
	if err := control.prepare(); err != nil {
		remove()
		return routeLaunch{}, err
	}
	if !host.current() {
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
	launch, err := control.modelLaunch(ctx, host, proxy, nil)
	if err != nil {
		clean()
		return routeLaunch{}, err
	}
	launch.cleanup = remove
	return launch, nil
}

func (c routeControl) prepare() error {
	for _, dir := range []string{c.home, c.cwd, c.tmp, c.profile} {
		if err := os.Mkdir(dir, 0700); err != nil {
			return err
		}
	}
	if !c.browser {
		if err := os.WriteFile(filepath.Join(c.profile, "config.toml"), []byte(routeControlConfig), 0600); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(c.profile, "environments.toml"),
		[]byte(routeControlEnvironments), 0600); err != nil {
		return err
	}
	return os.Symlink(c.auth, c.alias)
}

func (c routeControl) sealBrowserLogin() bool {
	if !c.browser || c.alias != filepath.Join(c.profile, "auth.json") || c.profile != filepath.Join(c.dir, "codex") {
		return false
	}
	resolved, err := filepath.EvalSymlinks(c.profile)
	if err != nil || resolved != c.profile {
		return false
	}
	target, err := os.Readlink(c.alias)
	if err != nil || target != c.auth || os.Remove(c.alias) != nil {
		return false
	}
	_, err = os.Lstat(c.alias)
	return os.IsNotExist(err)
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
	policy.WriteString("(version 1)\n(deny default)\n")
	policy.WriteString("(allow sysctl-read)\n(allow process-fork)\n(allow file-read-metadata)\n")
	policy.WriteString("(allow process-info* (target same-sandbox))\n(allow signal (target same-sandbox))\n")
	policy.WriteString("(allow mach-lookup (global-name \"com.apple.cfprefsd.daemon\") " +
		"(global-name \"com.apple.cfprefsd.agent\") (local-name \"com.apple.cfprefsd.agent\"))\n")
	policy.WriteString("(allow ipc-posix-shm-read* (ipc-posix-name-prefix \"apple.cfprefs.\"))\n")
	policy.WriteString("(allow user-preference-read (preference-domain \"com.openai.codex\"))\n")
	policy.WriteString("(allow file-read*")
	for _, system := range []string{"/System", "/usr/lib", "/usr/bin", "/bin", "/Library/Apple/System/Library", "/usr/share/icu", "/private/etc", "/etc", "/dev", c.dir} {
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
	fmt.Fprintf(&policy, " %s %s %s)\n(allow file-write* %s %s)\n(deny file-write* %s %s %s)\n(allow process-exec %s)\n",
		literal(c.auth), literal("/tmp"), literal("/System/Volumes/Data"), subpath(c.dir), literal("/dev/null"),
		literal(c.alias), literal(c.auth), literal(c.proxyCAPath()), literal(path))
	if proxy != "" {
		port := strings.TrimPrefix(proxy, "127.0.0.1:")
		policy.WriteString("(allow system-socket (socket-domain AF_INET))\n")
		fmt.Fprintf(&policy, "(allow network-outbound (remote ip %s))\n", strconv.Quote("localhost:"+port))
	}
	return policy.String()
}
