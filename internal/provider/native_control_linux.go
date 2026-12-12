package provider

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"agentworkspace/internal/domain"
	"golang.org/x/sys/unix"
)

const (
	nativeControlProgram      = "/.agent-workspace/codex-control"
	nativeControlTmp          = "/.agent-workspace/codex-tmp"
	nativeControlState        = "/.agent-workspace/codex-state"
	nativeControlWorkerSocket = "/.agent-workspace/codex-worker.sock"
	nativeControlEgressSocket = "/.agent-workspace/codex-egress.sock"
	nativeControlMCPSocket    = "/.agent-workspace/codex-mcp.sock"
	nativeControlRunnerArg    = "agent-workspace-codex-control-runner"
	nativeControlJailedArg    = "agent-workspace-codex-control-landlock"
	nativeControlEgressPort   = 31801
	nativeControlMCPPort      = 31802
	nativeControlDeniedPort   = 31803
	nativeControlNetRuleType  = 2
	nativePiEnvironmentFD     = 3
	nativePiEnvironmentLimit  = 64 << 10

	nativeControlFileRead = unix.LANDLOCK_ACCESS_FS_READ_FILE
	nativeControlFileExec = nativeControlFileRead | unix.LANDLOCK_ACCESS_FS_EXECUTE
	nativeControlDirRead  = nativeControlFileRead | unix.LANDLOCK_ACCESS_FS_READ_DIR
	nativeControlDirExec  = nativeControlDirRead | unix.LANDLOCK_ACCESS_FS_EXECUTE
	nativeControlDirWrite = unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_TRUNCATE |
		unix.LANDLOCK_ACCESS_FS_REMOVE_DIR | unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
		unix.LANDLOCK_ACCESS_FS_MAKE_DIR | unix.LANDLOCK_ACCESS_FS_MAKE_REG |
		unix.LANDLOCK_ACCESS_FS_MAKE_SYM | unix.LANDLOCK_ACCESS_FS_MAKE_SOCK |
		unix.LANDLOCK_ACCESS_FS_MAKE_FIFO | unix.LANDLOCK_ACCESS_FS_REFER
)

type nativeCodexControlSpec struct {
	Profile, ProjectDir, AuthPath, ConfigPath, EnvironmentsPath string
	EgressSocket, MCPSocket, WorkerSocket                       string
	CodeMode                                                    *linuxCodexMode
	FixtureCA                                                   string
	ModelOnly                                                   bool
	Session                                                     *nativeControlSession
}

type nativeControlSession struct {
	ExecutableFingerprint, AuthFingerprint string
}

type nativeControlMount struct {
	Source, Target string
	Device, Inode  uint64
	FileType       uint32
	Access         uint64
	Write          bool
}

type nativeControlPlan struct {
	Profile                 string
	Egress, MCP             bool
	ModelOnly               bool
	PiMachine               bool
	PiOrdinary              bool
	PiEnvironment           bool
	PiBinding               string
	PiProbe                 bool
	PiReadOnly              bool
	PiStage                 string
	PiMCPPath               string
	PiFixtureCA             bool
	CodeMode                bool
	CodeModeMainFingerprint string
	CodexFixtureCA          bool
	CodexSession            *nativeControlSession
	Mounts                  []nativeControlMount
}

func nativeCodexControlCommand(executable string, args []string, spec nativeCodexControlSpec) (*exec.Cmd, error) {
	if _, err := os.Stat("/usr/bin/bwrap"); err != nil {
		return nil, fmt.Errorf("缺少 Linux 控制进程所需的 bubblewrap: %w", err)
	}
	plan, err := prepareNativeControlPlan(executable, spec)
	if err != nil {
		return nil, err
	}
	cmd, err := nativeControlCommand(executable, args, spec.ProjectDir, plan)
	if err != nil {
		return nil, err
	}
	if spec.CodeMode != nil {
		cmd.ExtraFiles = []*os.File{spec.CodeMode.controlEnd}
	}
	return cmd, nil
}

func nativeControlCommand(executable string, args []string, cwd string, plan nativeControlPlan) (*exec.Cmd, error) {
	launcher, err := os.Executable()
	if err != nil {
		return nil, err
	}
	launcher, err = filepath.EvalSymlinks(launcher)
	if err != nil {
		return nil, err
	}

	bwrap := []string{"--unshare-user", "--unshare-ipc", "--unshare-pid", "--unshare-uts", "--unshare-net",
		"--disable-userns", "--die-with-parent", "--new-session", "--clearenv", "--dev", "/dev", "--proc", "/proc",
		"--tmpfs", nativeControlTmp, "--tmpfs", plan.Profile}
	for _, mount := range plan.Mounts {
		bind := "--ro-bind"
		if mount.Write {
			bind = "--bind"
		}
		bwrap = append(bwrap, bind, mount.Source, mount.Target)
	}
	for _, system := range []string{"/bin", "/sbin", "/lib", "/lib64"} {
		if target, err := os.Readlink(system); err == nil {
			bwrap = append(bwrap, "--symlink", target, system)
		} else if !os.IsNotExist(err) && !errors.Is(err, unix.EINVAL) {
			return nil, err
		}
	}
	bwrap = append(bwrap, "--ro-bind", launcher, nativeControlProgram, "--chdir", cwd, "--",
		nativeControlProgram, nativeControlRunnerArg)

	program, err := filepath.EvalSymlinks(executable)
	if err != nil {
		return nil, err
	}
	if plan.CodeMode {
		program = linuxCodexModeProgram
	}
	data, err := json.Marshal(plan)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command("/usr/bin/bwrap", append(append(bwrap, string(data), program), args...)...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
	return cmd, nil
}

func prepareNativeControlPlan(executable string, spec nativeCodexControlSpec) (nativeControlPlan, error) {
	plan := nativeControlPlan{
		Profile: spec.Profile, Egress: spec.EgressSocket != "", MCP: spec.MCPSocket != "", ModelOnly: spec.ModelOnly,
		CodeMode: spec.CodeMode != nil, CodexFixtureCA: spec.FixtureCA != "",
		CodexSession: spec.Session,
	}
	if (plan.ModelOnly && (spec.WorkerSocket != "" || plan.CodeMode || (!plan.Egress && (plan.MCP || plan.CodexFixtureCA)))) ||
		(!plan.ModelOnly && (!plan.Egress || spec.WorkerSocket == "")) {
		return plan, domain.Forbidden
	}
	if spec.Session != nil && (!plan.ModelOnly || !plan.Egress ||
		spec.Session.ExecutableFingerprint == "" || spec.Session.AuthFingerprint == "") {
		return plan, domain.Forbidden
	}
	for _, path := range []string{spec.ProjectDir, spec.Profile} {
		if err := nativeControlCheckCanonical(path); err != nil {
			return plan, err
		}
		for _, reserved := range []string{"/.agent-workspace", "/usr", "/bin", "/sbin", "/lib", "/lib64", "/etc", "/dev", "/proc", "/sys"} {
			if nativeControlOverlap(path, reserved) {
				return plan, domain.Forbidden
			}
		}
	}
	if err := nativeControlPrivate(spec.Profile, unix.S_IFDIR); err != nil {
		return plan, err
	}
	if plan.ModelOnly {
		if err := nativeControlPrivate(spec.ProjectDir, unix.S_IFDIR); err != nil {
			return plan, err
		}
		if contents, err := os.ReadDir(spec.ProjectDir); err != nil || len(contents) != 0 {
			return plan, domain.Forbidden
		}
	}
	for _, other := range []string{spec.Profile, spec.AuthPath, spec.ConfigPath, spec.EnvironmentsPath,
		spec.EgressSocket, spec.MCPSocket, spec.WorkerSocket, spec.FixtureCA} {
		if other != "" && nativeControlOverlap(spec.ProjectDir, other) {
			return plan, domain.Forbidden
		}
	}
	for _, input := range []struct {
		path, target string
		kind         uint32
	}{
		{spec.AuthPath, filepath.Join(spec.Profile, "auth.json"), unix.S_IFREG},
		{spec.ConfigPath, filepath.Join(spec.Profile, "config.toml"), unix.S_IFREG},
		{spec.EnvironmentsPath, filepath.Join(spec.Profile, "environments.toml"), unix.S_IFREG},
		{spec.EgressSocket, nativeControlEgressSocket, unix.S_IFSOCK},
		{spec.WorkerSocket, nativeControlWorkerSocket, unix.S_IFSOCK},
		{spec.MCPSocket, nativeControlMCPSocket, unix.S_IFSOCK},
	} {
		if input.path == "" && input.kind == unix.S_IFSOCK {
			continue
		}
		if err := nativeControlPrivate(input.path, input.kind); err != nil {
			return plan, err
		}
		if input.kind == unix.S_IFSOCK {
			if err := nativeControlPrivate(filepath.Dir(input.path), unix.S_IFDIR); err != nil {
				return plan, err
			}
		}
		access := uint64(nativeControlFileRead)
		if input.kind == unix.S_IFSOCK {
			access = 0
		}
		if err := plan.add(input.path, input.target, input.kind, access, false); err != nil {
			return plan, err
		}
	}
	for _, path := range []string{spec.AuthPath, spec.ConfigPath, spec.EnvironmentsPath} {
		if nativeControlOverlap(spec.Profile, path) {
			return plan, domain.Forbidden
		}
	}
	var auth unix.Stat_t
	if err := unix.Lstat(spec.AuthPath, &auth); err != nil {
		return plan, err
	}
	if auth.Nlink != 1 {
		return plan, domain.Forbidden
	}
	if err := plan.add(spec.Profile, nativeControlState, unix.S_IFDIR, nativeControlDirRead|nativeControlDirWrite, true); err != nil {
		return plan, err
	}
	for _, name := range []string{"sessions", "archived_sessions"} {
		path := filepath.Join(spec.Profile, name)
		if err := os.Mkdir(path, 0700); err != nil && !os.IsExist(err) {
			return plan, err
		}
		if err := nativeControlPrivate(path, unix.S_IFDIR); err != nil {
			return plan, err
		}
		if err := plan.add(path, path, unix.S_IFDIR, nativeControlDirRead|nativeControlDirWrite, true); err != nil {
			return plan, err
		}
	}
	if err := plan.add(spec.ProjectDir, spec.ProjectDir, unix.S_IFDIR, nativeControlDirRead, false); err != nil {
		return plan, err
	}
	program, err := filepath.EvalSymlinks(executable)
	if err != nil {
		return plan, err
	}
	if !filepath.IsAbs(program) || nativeControlOverlap(program, spec.Profile) || nativeControlOverlap(program, spec.ProjectDir) {
		return plan, domain.Forbidden
	}
	target := program
	if spec.CodeMode != nil {
		target = linuxCodexModeProgram
		if err := plan.add(spec.CodeMode.launcher, linuxCodexModeTrampoline, unix.S_IFREG, nativeControlFileExec, false); err != nil {
			return plan, err
		}
	}
	if err := plan.add(program, target, unix.S_IFREG, nativeControlFileExec, false); err != nil {
		return plan, err
	}
	if spec.CodeMode != nil {
		entry := plan.Mounts[len(plan.Mounts)-1]
		if entry.Device != spec.CodeMode.main.device || entry.Inode != spec.CodeMode.main.inode {
			return plan, *executableChanged
		}
		plan.CodeModeMainFingerprint = spec.CodeMode.main.fingerprint()
	}
	if spec.FixtureCA != "" {
		if err := nativeControlPrivate(spec.FixtureCA, unix.S_IFREG); err != nil {
			return plan, err
		}
		if err := plan.add(spec.FixtureCA, linuxCodexFixtureCA, unix.S_IFREG, nativeControlFileRead, false); err != nil {
			return plan, err
		}
	}
	systemDirs := []string{"/usr", "/bin", "/sbin", "/lib", "/lib64"}
	if spec.Session != nil {
		systemDirs = []string{"/usr/lib", "/usr/lib64", "/lib", "/lib64"}
	}
	for _, path := range append(systemDirs, "/etc/ssl/certs", "/etc/ld.so.cache", "/etc/passwd", "/etc/group", "/etc/nsswitch.conf") {
		var st unix.Stat_t
		err := unix.Lstat(path, &st)
		if errors.Is(err, unix.ENOENT) || (err == nil && st.Mode&unix.S_IFMT == unix.S_IFLNK) {
			continue
		}
		if err != nil {
			return plan, err
		}
		kind := st.Mode & unix.S_IFMT
		access := uint64(nativeControlFileRead)
		if kind == unix.S_IFDIR {
			access = nativeControlDirRead
			if !plan.ModelOnly {
				access = nativeControlDirExec
			}
		}
		if kind != unix.S_IFDIR && kind != unix.S_IFREG {
			return plan, domain.Forbidden
		}
		if err := plan.add(path, path, kind, access, false); err != nil {
			return plan, err
		}
	}
	return plan, nil
}

func (plan *nativeControlPlan) add(source, target string, fileType uint32, access uint64, write bool) error {
	var st unix.Stat_t
	if err := unix.Lstat(source, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != fileType {
		return domain.Forbidden
	}
	plan.Mounts = append(plan.Mounts, nativeControlMount{
		Source: source, Target: target, Device: uint64(st.Dev), Inode: st.Ino, FileType: fileType,
		Access: access, Write: write,
	})
	return nil
}

func nativeControlCheckCanonical(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return domain.Invalid
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	if resolved != path {
		return domain.Forbidden
	}
	return nil
}

func nativeControlPrivate(path string, fileType uint32) error {
	if err := nativeControlCheckCanonical(path); err != nil {
		return err
	}
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != fileType || st.Mode&0077 != 0 || st.Uid != uint32(os.Geteuid()) {
		return domain.Forbidden
	}
	return nil
}

func nativeControlOverlap(a, b string) bool {
	return a == "/" || b == "/" || a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

func init() {
	if len(os.Args) < 4 || os.Args[0] != nativeControlProgram {
		return
	}
	var plan nativeControlPlan
	if json.Unmarshal([]byte(os.Args[2]), &plan) != nil || !filepath.IsAbs(os.Args[3]) {
		os.Exit(125)
	}
	switch os.Args[1] {
	case nativeControlRunnerArg:
		if err := runNativeControl(plan); err != nil {
			var commandExit *exec.ExitError
			if errors.As(err, &commandExit) && commandExit.ExitCode() > 0 {
				os.Exit(commandExit.ExitCode())
			}
			fmt.Fprintln(os.Stderr, "Linux Codex 控制进程启动失败")
			os.Exit(125)
		}
		os.Exit(0)
	case nativeControlJailedArg:
		runtime.LockOSThread()
		if err := restrictNativeControl(plan); err != nil {
			fmt.Fprintln(os.Stderr, "Linux Codex 控制进程权限边界未验证")
			os.Exit(125)
		}
		env := os.Environ()
		if plan.PiEnvironment {
			modelEnv, err := receiveOrdinaryPiEnvironment()
			if err != nil {
				os.Exit(125)
			}
			env = append(env, modelEnv...)
		}
		_ = unix.Exec(os.Args[3], os.Args[3:], env)
		os.Exit(126)
	}
}

func runNativeControl(plan nativeControlPlan) error {
	if plan.PiMachine && (!plan.ModelOnly || plan.PiStage != "" || plan.MCP || plan.CodeMode || plan.CodexFixtureCA || plan.CodexSession != nil) {
		return domain.Forbidden
	}
	if plan.PiEnvironment && (!plan.PiOrdinary || !plan.ModelOnly || plan.PiMachine || plan.CodeMode || plan.PiStage != "") {
		return domain.Forbidden
	}
	if os.Getpid() <= 1 || os.Getppid() != 1 {
		return domain.Forbidden
	}
	interfaces, err := net.Interfaces()
	if err != nil || len(interfaces) != 1 || interfaces[0].Flags&net.FlagLoopback == 0 {
		return domain.Forbidden
	}
	for _, mount := range plan.Mounts {
		var st unix.Stat_t
		if err := unix.Lstat(mount.Target, &st); err != nil {
			return err
		}
		if st.Mode&unix.S_IFMT != mount.FileType || uint64(st.Dev) != mount.Device || st.Ino != mount.Inode {
			return domain.Forbidden
		}
		if plan.CodexSession != nil && mount.FileType == unix.S_IFREG && nativeControlOverlap(plan.Profile, mount.Target) {
			var fs unix.Statfs_t
			if err := unix.Statfs(mount.Target, &fs); err != nil {
				return err
			}
			if mount.Write || fs.Flags&unix.ST_RDONLY == 0 {
				return domain.Forbidden
			}
		}
	}
	if plan.CodeMode {
		main, err := executableStat(linuxCodexModeProgram)
		if err != nil || main.fingerprint() != plan.CodeModeMainFingerprint || plan.PiStage != "" || plan.ModelOnly {
			return domain.Forbidden
		}
	}
	if session := plan.CodexSession; session != nil {
		for _, binding := range []struct{ path, fingerprint string }{
			{os.Args[3], session.ExecutableFingerprint},
			{filepath.Join(plan.Profile, "auth.json"), session.AuthFingerprint},
		} {
			current, err := executableStat(binding.path)
			if err != nil || current.fingerprint() != binding.fingerprint {
				return domain.Forbidden
			}
		}
	}

	cmd := exec.Command(nativeControlProgram, append([]string{nativeControlJailedArg}, os.Args[2:]...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	authDenied := "https://" + nativeControlAddress(nativeControlDeniedPort)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C", "HOME=" + nativeControlTmp,
		"TMPDIR=" + nativeControlTmp, "CODEX_HOME=" + plan.Profile,
		"CODEX_SQLITE_HOME=" + nativeControlState, "NO_PROXY=127.0.0.1",
		"CODEX_REFRESH_TOKEN_URL_OVERRIDE=" + authDenied + "/oauth/token",
		"CODEX_REVOKE_TOKEN_URL_OVERRIDE=" + authDenied + "/oauth/revoke",
	}
	certPath := filepath.Join(nativeControlTmp, "proxy-ca.pem")
	if plan.Egress {
		cert, ca, err := nativeControlTLS()
		if err != nil {
			return err
		}
		if plan.PiFixtureCA {
			if plan.PiStage == "" && !plan.PiMachine && !plan.PiOrdinary {
				return domain.Forbidden
			}
			extra, err := os.ReadFile(nativePiModelCA)
			if err != nil {
				return err
			}
			ca = append(ca, extra...)
		}
		if plan.CodexFixtureCA {
			extra, err := os.ReadFile(linuxCodexFixtureCA)
			if err != nil {
				return err
			}
			ca = append(ca, extra...)
		}
		if err := os.WriteFile(certPath, ca, 0400); err != nil {
			return err
		}
		egress, err := tls.Listen("tcp4", nativeControlAddress(nativeControlEgressPort), &tls.Config{
			Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12,
		})
		if err != nil {
			return err
		}
		proxy := newNativeControlBridge(context.Background(), egress, "unix", nativeControlEgressSocket)
		defer proxy.Close()
		cmd.Env = append(cmd.Env, "CODEX_CA_CERTIFICATE="+certPath,
			"HTTPS_PROXY=https://"+nativeControlAddress(nativeControlEgressPort))
	}
	if plan.MCP {
		local, err := net.Listen("tcp4", nativeControlAddress(nativeControlMCPPort))
		if err != nil {
			return err
		}
		mcp := newNativeControlBridge(context.Background(), local, "unix", nativeControlMCPSocket)
		defer mcp.Close()
	}

	if plan.PiStage != "" {
		if plan.PiProbe {
			if plan.Egress || plan.MCP || plan.ModelOnly {
				return domain.Forbidden
			}
			cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C", "HOME=" + nativeControlTmp, "TMPDIR=" + nativeControlTmp,
				"PI_CODING_AGENT_DIR=" + plan.Profile, "PI_OFFLINE=1", "DO_NOT_TRACK=1",
				"AW_PI_NATIVE_URL=http://127.0.0.1:9" + piNativeToolPath,
				"AW_PI_NATIVE_TOKEN_FILE=" + filepath.Join(plan.PiStage, nativePiToolToken),
				"AW_PI_NATIVE_ACK_FILE=" + filepath.Join(plan.PiStage, nativePiToolAck)}
		} else {
			if !plan.Egress || plan.ModelOnly {
				return domain.Forbidden
			}
			toolListener, err := net.Listen("tcp4", nativeControlAddress(nativePiToolsPort))
			if err != nil {
				return err
			}
			tools := newNativeControlBridge(context.Background(), toolListener, "unix", nativePiToolsSocket)
			defer tools.Close()
			cmd.Env = nativePiControlEnv(plan, certPath)
		}
	}
	if plan.PiMachine || plan.PiOrdinary {
		cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C", "HOME=" + nativeControlTmp, "TMPDIR=" + nativeControlTmp,
			"PI_CODING_AGENT_DIR=" + plan.Profile, "PI_OFFLINE=1", "DO_NOT_TRACK=1"}
		if plan.Egress {
			proxyURL := "https://" + nativeControlAddress(nativeControlEgressPort)
			cmd.Env = append(cmd.Env, "HTTP_PROXY="+proxyURL, "HTTPS_PROXY="+proxyURL, "NODE_EXTRA_CA_CERTS="+certPath)
		}
		if plan.PiOrdinary && plan.MCP {
			cmd.Env = append(cmd.Env, "NO_PROXY="+nativeControlAddress(nativeControlMCPPort),
				"AW_MEMBER_MCP_URL=http://"+nativeControlAddress(nativeControlMCPPort)+plan.PiMCPPath,
				"AW_MEMBER_MCP_BINDING_FILE="+plan.PiBinding)
		}
	}
	if !plan.CodeMode {
		if plan.PiEnvironment {
			channel := os.NewFile(nativePiEnvironmentFD, "pi-environment")
			defer channel.Close()
			cmd.ExtraFiles = []*os.File{channel}
		}
		return cmd.Run()
	}
	control := os.NewFile(linuxCodexControlFD, "codex-code-mode-control")
	unix.CloseOnExec(linuxCodexControlFD)
	cmd.ExtraFiles = []*os.File{control}
	cmd.Env = append(cmd.Env, linuxCodexModeEnvironment)
	err = cmd.Start()
	_ = control.Close()
	if err != nil {
		return err
	}
	return cmd.Wait()
}

func receiveOrdinaryPiEnvironment() ([]string, error) {
	defer unix.Close(nativePiEnvironmentFD)
	payload := make([]byte, nativePiEnvironmentLimit)
	n, _, flags, _, err := unix.Recvmsg(nativePiEnvironmentFD, payload, nil, 0)
	var env []string
	if err != nil || flags&unix.MSG_TRUNC != 0 || json.Unmarshal(payload[:n], &env) != nil || len(env) == 0 {
		return nil, domain.Forbidden
	}
	for _, item := range env {
		name, value, ok := strings.Cut(item, "=")
		if !ok || !ordinaryPiEnvironmentName(name) || value == "" || strings.ContainsRune(value, 0) {
			return nil, domain.Forbidden
		}
	}
	return env, nil
}

func nativeControlAddress(port int) string {
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
}

func nativeControlMCPEndpoint(endpoint string) (*url.URL, error) {
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Scheme != "http" || parsed.User != nil || parsed.Fragment != "" ||
		parsed.RawQuery != "" || parsed.ForceQuery || parsed.RawPath != "" ||
		(parsed.Path != domain.MemberMCPPath && parsed.Path != domain.VerifierMCPPath) || !mcpLoopback(parsed.Hostname()) {
		return nil, domain.Invalid
	}
	if port, err := strconv.ParseUint(parsed.Port(), 10, 16); err != nil || port == 0 {
		return nil, domain.Invalid
	}
	return parsed, nil
}

func nativeControlMCPURL(endpoint string) (string, error) {
	parsed, err := nativeControlMCPEndpoint(endpoint)
	if err != nil {
		return "", err
	}
	parsed.Host = nativeControlAddress(nativeControlMCPPort)
	return parsed.String(), nil
}

type nativeControlMCPBridge struct {
	cancel context.CancelFunc
	done   chan struct{}
	err    error
}

func startNativeControlMCPBridge(ctx context.Context, socketPath, endpoint string) (*nativeControlMCPBridge, error) {
	return startNativeControlSessionMCPBridge(ctx, socketPath, endpoint, "")
}

func startNativeControlSessionMCPBridge(ctx context.Context, socketPath, endpoint, token string) (*nativeControlMCPBridge, error) {
	parsed, err := nativeControlMCPEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(socketPath) || filepath.Clean(socketPath) != socketPath {
		return nil, domain.Invalid
	}
	if err := nativeControlPrivate(filepath.Dir(socketPath), unix.S_IFDIR); err != nil {
		return nil, err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socketPath, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(socketPath, 0600); err != nil {
		return nil, errors.Join(err, listener.Close())
	}

	target := &url.URL{Scheme: "http", Host: parsed.Host}
	dialer := net.Dialer{Timeout: 3 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "tcp", target.Host)
		},
		DisableCompression:  true,
		MaxConnsPerHost:     32,
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     30 * time.Second,
	}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(request *httputil.ProxyRequest) {
			request.SetURL(target)
			request.Out.Host = target.Host
		},
		Transport:     transport,
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			http.Error(w, "无法连接本地成员接口", http.StatusBadGateway)
		},
	}
	ctx, cancel := context.WithCancel(ctx)
	server := &http.Server{
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    32 << 10,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Host != nativeControlAddress(nativeControlMCPPort) {
				http.Error(w, "本地成员接口地址不匹配", http.StatusForbidden)
				return
			}
			if r.RequestURI != parsed.Path || r.URL.Path != parsed.Path || r.URL.RawPath != "" || r.URL.IsAbs() {
				http.NotFound(w, r)
				return
			}
			if r.Method != http.MethodPost || r.Header.Get("Upgrade") != "" {
				http.Error(w, "本地成员接口仅接受 POST 请求", http.StatusMethodNotAllowed)
				return
			}
			if token != "" {
				auth := r.Header.Values("Authorization")
				if len(auth) != 1 || subtle.ConstantTimeCompare([]byte(auth[0]), []byte("Bearer "+token)) != 1 {
					http.Error(w, "本地成员接口仅接受当前会话授权", http.StatusForbidden)
					return
				}
			}
			proxy.ServeHTTP(w, r)
		}),
	}
	bridge := &nativeControlMCPBridge{cancel: cancel, done: make(chan struct{})}
	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		defer cancel()
		_ = server.Serve(listener)
	}()
	go func() {
		defer close(bridge.done)
		<-ctx.Done()
		bridge.err = server.Close()
		transport.CloseIdleConnections()
		<-serveDone
	}()
	return bridge, nil
}

func (bridge *nativeControlMCPBridge) Close() error {
	bridge.cancel()
	<-bridge.done
	return bridge.err
}

type nativeControlBridge struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func newNativeControlBridge(ctx context.Context, listener net.Listener, network, address string) *nativeControlBridge {
	ctx, cancel := context.WithCancel(ctx)
	bridge := &nativeControlBridge{cancel: cancel, done: make(chan struct{})}
	go bridge.serve(ctx, listener, network, address)
	return bridge
}

func (bridge *nativeControlBridge) serve(ctx context.Context, listener net.Listener, network, address string) {
	defer close(bridge.done)
	var active sync.WaitGroup
	defer active.Wait()
	stopClosing := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stopClosing()
	defer bridge.cancel()
	defer listener.Close()
	slots := make(chan struct{}, 32)
	for {
		client, err := listener.Accept()
		if err != nil {
			return
		}
		select {
		case slots <- struct{}{}:
			active.Go(func() {
				defer func() { <-slots }()
				bridgeNativeControlStream(ctx, client, network, address)
			})
		default:
			_ = client.Close()
		}
	}
}

func (bridge *nativeControlBridge) Close() error {
	bridge.cancel()
	<-bridge.done
	return nil
}

func bridgeNativeControlStream(ctx context.Context, client net.Conn, network, address string) {
	defer client.Close()
	dialer := net.Dialer{Timeout: 3 * time.Second}
	peer, err := dialer.DialContext(ctx, network, address)
	if err != nil {
		return
	}
	defer peer.Close()
	defer context.AfterFunc(ctx, func() {
		_ = client.Close()
		_ = peer.Close()
	})()
	var delivery sync.WaitGroup
	delivery.Go(func() {
		_, _ = io.Copy(peer, client)
		_ = peer.(interface{ CloseWrite() error }).CloseWrite()
	})
	_, _ = io.Copy(client, peer)
	_ = client.Close()
	_ = peer.Close()
	delivery.Wait()
}

func restrictNativeControl(plan nativeControlPlan) error {
	abi, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if errno != 0 {
		return errno
	}
	if abi < 4 {
		return domain.Forbidden
	}
	attrs := unix.LandlockRulesetAttr{
		Handled_access_fs: nativeControlDirExec | nativeControlDirWrite |
			unix.LANDLOCK_ACCESS_FS_MAKE_CHAR | unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK,
		Handled_access_net: unix.LANDLOCK_ACCESS_NET_BIND_TCP | unix.LANDLOCK_ACCESS_NET_CONNECT_TCP,
	}
	size := unsafe.Offsetof(attrs.Scoped)
	if abi >= 6 {
		attrs.Scoped = unix.LANDLOCK_SCOPE_ABSTRACT_UNIX_SOCKET | unix.LANDLOCK_SCOPE_SIGNAL
		size += unsafe.Sizeof(attrs.Scoped)
	}
	if abi >= 9 {
		attrs.Handled_access_fs |= unix.LANDLOCK_ACCESS_FS_RESOLVE_UNIX
	}
	if abi >= 10 {
		attrs.Handled_access_net |= unix.LANDLOCK_ACCESS_NET_BIND_UDP | unix.LANDLOCK_ACCESS_NET_CONNECT_SEND_UDP
	}
	ruleset, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attrs)), size, 0)
	if errno != 0 {
		return errno
	}
	defer unix.Close(int(ruleset))
	for _, mount := range plan.Mounts {
		access := mount.Access
		if abi >= 9 && mount.Target == nativeControlWorkerSocket {
			access |= unix.LANDLOCK_ACCESS_FS_RESOLVE_UNIX
		}
		if access != 0 {
			if err := nativeControlFileRule(ruleset, mount.Target, access); err != nil {
				return err
			}
		}
	}
	for _, rule := range []struct {
		path string
		mask uint64
	}{
		{plan.Profile, nativeControlDirRead | nativeControlDirWrite},
		{nativeControlTmp, nativeControlDirRead | nativeControlDirWrite},
		{"/dev/null", nativeControlFileRead | unix.LANDLOCK_ACCESS_FS_WRITE_FILE},
		{"/dev/urandom", nativeControlFileRead},
		{"/dev/random", nativeControlFileRead},
	} {
		if err := nativeControlFileRule(ruleset, rule.path, rule.mask); err != nil {
			return err
		}
	}

	if !plan.ModelOnly {
		if err := nativeControlFileRule(ruleset, nativeControlProgram, nativeControlFileExec); err != nil {
			return err
		}
	}
	var ports []uint64
	if plan.Egress {
		ports = append(ports, nativeControlEgressPort)
	}
	if plan.PiStage != "" && !plan.PiProbe {
		ports = append(ports, nativePiToolsPort)
	}
	if plan.PiStage != "" || plan.PiMachine || plan.PiOrdinary {
		for _, path := range []string{"/proc/self/cgroup", "/proc/self/maps", "/proc/self/statm", "/proc/stat",
			"/proc/sys/vm/mmap_min_addr", "/proc/sys/vm/overcommit_memory"} {
			if err := nativeControlFileRule(ruleset, path, nativeControlFileRead); err != nil {
				return err
			}
		}
	}
	if plan.MCP {
		ports = append(ports, nativeControlMCPPort)
	}
	for _, port := range ports {
		rule := [2]uint64{unix.LANDLOCK_ACCESS_NET_CONNECT_TCP, port}
		if _, _, errno := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, ruleset, nativeControlNetRuleType,
			uintptr(unsafe.Pointer(&rule)), 0, 0, 0); errno != 0 {
			return errno
		}
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return err
	}
	if _, _, errno := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, ruleset, 0, 0); errno != 0 {
		return errno
	}
	return nil
}

func nativeControlFileRule(ruleset uintptr, path string, access uint64) error {
	fd, err := unix.Open(path, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	rule := unix.LandlockPathBeneathAttr{Allowed_access: access, Parent_fd: int32(fd)}
	if _, _, errno := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, ruleset, unix.LANDLOCK_RULE_PATH_BENEATH,
		uintptr(unsafe.Pointer(&rule)), 0, 0, 0); errno != 0 {
		return errno
	}
	return nil
}
