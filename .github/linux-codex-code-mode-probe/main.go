package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"time"
	"unsafe"

	"agentworkspace/internal/localsandbox"
	"golang.org/x/sys/unix"
)

const (
	launcher     = "/.aw/probe"
	program      = "/.aw/bin/codex"
	trampoline   = "/.aw/bin/codex-code-mode-host"
	modelSocket  = "/.aw/model.sock"
	workerSocket = "/.aw/worker.sock"
	modelAddress = "127.0.0.1:31811"
)

func main() {
	var err error
	switch {
	case filepath.Base(os.Args[0]) == "codex-code-mode-host":
		err = codeModeRelay()
	case len(os.Args) == 6 && os.Args[1] == "control":
		err = control(os.Args[2], os.Args[3], os.Args[4], os.Args[5])
	case len(os.Args) == 2 && os.Args[1] == "boxed-controller":
		err = boxedController()
	case len(os.Args) == 2 && os.Args[1] == "exec-relay":
		err = execRelay()
	case len(os.Args) == 5 && os.Args[1] == "boxed-worker":
		err = boxedWorker(os.Args[2], os.Args[3], os.Args[4])
	case len(os.Args) == 6 && os.Args[1] == "boxed-helper":
		err = boxedHelper(os.Args[2], os.Args[3], os.Args[4], os.Args[5])
	default:
		err = errors.New("invalid synthetic launcher invocation")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "linux Code Mode prototype:", err)
		os.Exit(1)
	}
}

func pair() (*os.File, *os.File, error) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	return os.NewFile(uintptr(fds[0]), "pair-left"), os.NewFile(uintptr(fds[1]), "pair-right"), nil
}

func fromFile(file *os.File) (*net.UnixConn, error) {
	conn, err := net.FileConn(file)
	_ = file.Close()
	if err != nil {
		return nil, err
	}
	peer, ok := conn.(*net.UnixConn)
	if !ok {
		_ = conn.Close()
		return nil, errors.New("expected anonymous Unix stream")
	}
	return peer, nil
}

func control(codex, helper, root, port string) (err error) {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	project := filepath.Join(root, "project")
	workerHome := filepath.Join(root, "worker")
	helperHome := filepath.Join(workerHome, "helper")
	staged := filepath.Join(root, "pinned")
	state := filepath.Join(root, "controller")
	auth := filepath.Join(root, "auth-host", "auth.json")
	sibling := filepath.Join(root, "sibling")
	for _, dir := range []string{workerHome, helperHome, staged, state} {
		if err := os.Mkdir(dir, 0700); err != nil {
			return err
		}
	}
	for _, input := range []struct{ name, source string }{{"codex", codex}, {"codex-helper", helper}} {
		if err := os.Link(input.source, filepath.Join(staged, input.name)); err != nil {
			return err
		}
	}
	config := fmt.Sprintf(`
model = "gpt-6-luna"
model_provider = "fixture"
check_for_update_on_startup = false
cli_auth_credentials_store = "file"
web_search = "disabled"
project_doc_max_bytes = 0
sandbox_mode = "read-only"
approval_policy = "never"
[analytics]
enabled = false
[features]
apps = false
plugins = false
hooks = false
shell_tool = true
unified_exec = true
code_mode = false
[features.code_mode_host]
enabled = true
disable_in_process_fallback = true
[model_providers.fixture]
name = "Synthetic local Responses"
base_url = "http://%s/v1"
requires_openai_auth = true
wire_api = "responses"
stream_max_retries = 0
supports_websockets = false
`, modelAddress)
	environment := fmt.Sprintf(`
default = "worker"
include_local = false
[[environments]]
id = "worker"
program = %s
args = ["exec-relay"]
cwd = %s
initialize_timeout_sec = 8.0
`, strconv.Quote(launcher), strconv.Quote(project))
	for name, payload := range map[string]string{"config.toml": config, "environments.toml": environment} {
		if err := os.WriteFile(filepath.Join(state, name), []byte(payload), 0600); err != nil {
			return err
		}
	}

	codeControl, codeWorker, err := pair()
	if err != nil {
		return err
	}
	defer codeControl.Close()
	defer codeWorker.Close()
	execHost, execWorker, err := pair()
	if err != nil {
		return err
	}
	defer execHost.Close()
	defer execWorker.Close()
	hostWorkerPath := filepath.Join(state, "worker.sock")
	execServer, err := net.Listen("unix", hostWorkerPath)
	if err != nil {
		return err
	}
	defer execServer.Close()
	execPeer, err := fromFile(execHost)
	if err != nil {
		return err
	}
	defer execPeer.Close()
	go func() {
		client, err := execServer.Accept()
		if err == nil {
			bridge(client, execPeer)
		}
	}()

	hostModelPath := filepath.Join(state, "model.sock")
	modelServer, err := net.Listen("unix", hostModelPath)
	if err != nil {
		return err
	}
	defer modelServer.Close()
	go forward(modelServer, "tcp4", "127.0.0.1:"+port)

	spec := localsandbox.Spec{WorkingDir: project, WritableRoots: []string{project},
		ToolchainRoots: []string{staged}, PrivateDir: workerHome, ProtectedPaths: []string{auth, sibling, state}}
	worker, err := localsandbox.Command(self, []string{"boxed-worker", staged, helperHome, project}, spec)
	if err != nil {
		return err
	}
	worker.Stdin, worker.Stdout, worker.Stderr = execWorker, execWorker, os.Stderr
	fence, err := localsandbox.Attach(worker)
	if err != nil {
		return err
	}
	defer fence.Close()
	worker.ExtraFiles = append(worker.ExtraFiles, codeWorker)
	if err := worker.Start(); err != nil {
		return err
	}
	_ = execWorker.Close()
	_ = codeWorker.Close()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = fence.Stop()
		drained := fence.Drained(ctx)
		if drained != nil {
			_ = worker.Process.Kill()
		}
		_ = worker.Wait()
		fmt.Fprintf(os.Stderr, "mode-worker-drained=%t\n", drained == nil)
		err = errors.Join(err, drained)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	receipt, err := fence.Ready(ctx)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "mode-worker-ready pid=%d pidns=%d netns=%d landlock=%d\n",
		receipt.PID, receipt.PIDNamespace, receipt.NetworkNamespace, receipt.LandlockABI)
	if err := fence.Permit(); err != nil {
		return err
	}

	args := []string{"--unshare-user", "--unshare-pid", "--unshare-net", "--unshare-ipc", "--unshare-uts",
		"--disable-userns", "--die-with-parent", "--new-session", "--clearenv", "--dev", "/dev", "--proc", "/proc",
		"--tmpfs", "/tmp", "--ro-bind", "/usr", "/usr",
		"--ro-bind", self, launcher, "--ro-bind", self, trampoline, "--ro-bind", codex, program,
		"--ro-bind", project, project, "--bind", state, "/.aw/profile",
		"--ro-bind", auth, "/.aw/profile/auth.json", "--ro-bind", filepath.Join(state, "config.toml"), "/.aw/profile/config.toml",
		"--ro-bind", filepath.Join(state, "environments.toml"), "/.aw/profile/environments.toml",
		"--ro-bind", hostWorkerPath, workerSocket, "--ro-bind", hostModelPath, modelSocket}
	for _, path := range []string{"/bin", "/lib", "/lib64"} {
		if physical, err := os.Readlink(path); err == nil {
			args = append(args, "--symlink", physical, path)
		}
	}
	args = append(args, "--chdir", project, "--", launcher, "boxed-controller")
	cmd := exec.Command("/usr/bin/bwrap", args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.ExtraFiles = []*os.File{codeControl}
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = codeControl.Close()
	return cmd.Wait()
}

func boxedController() error {
	var stat unix.Statfs_t
	if err := unix.Statfs("/.aw/profile/auth.json", &stat); err != nil || stat.Flags&unix.ST_RDONLY == 0 {
		return errors.New("synthetic credential mount did not become read-only")
	}
	mode := os.NewFile(3, "control-code-mode")
	unix.CloseOnExec(3)
	model, err := net.Listen("tcp4", modelAddress)
	if err != nil {
		return err
	}
	defer model.Close()
	go forward(model, "unix", modelSocket)
	fmt.Fprintln(os.Stderr, "control-auth-readonly=true")
	cmd := exec.Command(program, "app-server", "--strict-config", "--listen", "stdio://")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C", "HOME=/tmp", "TMPDIR=/tmp",
		"CODEX_HOME=/.aw/profile", "AW_CODEX_CODE_MODE_FD=3"}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.ExtraFiles = []*os.File{mode}
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = mode.Close()
	return cmd.Wait()
}

func execRelay() error {
	conn, err := net.Dial("unix", workerSocket)
	if err != nil {
		return err
	}
	return interchange(conn.(*net.UnixConn))
}

func codeModeRelay() error {
	if len(os.Args) != 3 || os.Args[1] != "--listen" || os.Args[2] != "grpc+stdio://" || os.Getenv("AW_CODEX_CODE_MODE_FD") != "3" {
		return errors.New("unexpected helper launch")
	}
	os.Clearenv()
	peer, err := fromFile(os.NewFile(3, "control-code-mode-relay"))
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "codex-trampoline-fd=true")
	return interchange(peer)
}

func interchange(peer *net.UnixConn) error {
	defer peer.Close()
	go func() {
		_, _ = io.Copy(peer, os.Stdin)
		_ = peer.CloseWrite()
	}()
	_, err := io.Copy(os.Stdout, peer)
	return err
}

func forward(listener net.Listener, network, address string) {
	for {
		client, err := listener.Accept()
		if err != nil {
			return
		}
		go func() {
			peer, err := net.DialTimeout(network, address, 5*time.Second)
			if err != nil {
				_ = client.Close()
				return
			}
			bridge(client, peer)
		}()
	}
}

type writeCloser interface{ CloseWrite() error }

func bridge(a, b net.Conn) {
	defer a.Close()
	defer b.Close()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(a, b)
		_ = a.(writeCloser).CloseWrite()
	}()
	_, _ = io.Copy(b, a)
	_ = b.(writeCloser).CloseWrite()
	wg.Wait()
}

func boxedWorker(stage, scratch, project string) error {
	if os.Getppid() != 1 {
		return errors.New("worker is outside expected PID namespace")
	}
	path, err := os.Executable()
	if err != nil {
		return err
	}
	codeMode := os.NewFile(4, "worker-code-mode")
	unix.CloseOnExec(4)
	helper := exec.Command(path, "boxed-helper", filepath.Join(stage, "codex-helper"), scratch, project, filepath.Join(filepath.Dir(project), "auth-host", "auth.json"))
	helper.Dir = scratch
	helper.Env = []string{"LC_ALL=C", "PATH=", "HOME=" + scratch, "TMPDIR=" + scratch, "CODEX_HOME=" + scratch}
	helper.Stdin, helper.Stdout, helper.Stderr = codeMode, codeMode, os.Stderr
	if err := helper.Start(); err != nil {
		return err
	}
	_ = codeMode.Close()
	defer helper.Process.Kill()
	worker := exec.Command(filepath.Join(stage, "codex"), "exec-server", "--listen", "stdio")
	worker.Stdin, worker.Stdout, worker.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := worker.Start(); err != nil {
		return err
	}
	defer worker.Process.Kill()
	exited := make(chan error, 2)
	go func() { exited <- helper.Wait() }()
	go func() { exited <- worker.Wait() }()
	// The real provider needs the exec server until control has closed the whole
	// turn. A real helper exit after a complete stdio close is expected.
	err = <-exited
	return err
}

func boxedHelper(official, scratch, project, auth string) error {
	runtime.LockOSThread()
	if err := restrictHelper(official, scratch); err != nil {
		return err
	}
	if _, err := os.ReadDir(project); !errors.Is(err, unix.EACCES) {
		return fmt.Errorf("helper project visibility unexpected: %v", err)
	}
	if _, err := os.ReadFile(auth); !errors.Is(err, os.ErrNotExist) && !errors.Is(err, unix.EACCES) {
		return fmt.Errorf("helper synthetic auth visibility unexpected: %v", err)
	}
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err == nil {
		_ = unix.Close(fd)
	}
	if !errors.Is(err, unix.EPERM) {
		return fmt.Errorf("helper new network socket outcome unexpected: %v", err)
	}
	pidns, err := os.Readlink("/proc/self/ns/pid")
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "helper-landlock=true network-denied=true auth-denied=true project-denied=true helperns=%s\n", pidns)
	return unix.Exec(official, []string{official, "--listen", "grpc+stdio://"}, os.Environ())
}

func restrictHelper(official, scratch string) error {
	read := uint64(unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR)
	execute := uint64(unix.LANDLOCK_ACCESS_FS_EXECUTE)
	write := uint64(unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_TRUNCATE |
		unix.LANDLOCK_ACCESS_FS_REMOVE_DIR | unix.LANDLOCK_ACCESS_FS_REMOVE_FILE | unix.LANDLOCK_ACCESS_FS_MAKE_DIR |
		unix.LANDLOCK_ACCESS_FS_MAKE_REG | unix.LANDLOCK_ACCESS_FS_MAKE_FIFO | unix.LANDLOCK_ACCESS_FS_REFER)
	attrs := unix.LandlockRulesetAttr{Handled_access_fs: read | write | execute,
		Handled_access_net: unix.LANDLOCK_ACCESS_NET_BIND_TCP | unix.LANDLOCK_ACCESS_NET_CONNECT_TCP}
	ruleset, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attrs)), unsafe.Offsetof(attrs.Scoped), 0)
	if errno != 0 {
		return errno
	}
	defer unix.Close(int(ruleset))
	for path, access := range map[string]uint64{official: uint64(unix.LANDLOCK_ACCESS_FS_READ_FILE) | execute,
		scratch: read | write, "/dev/null": unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_WRITE_FILE,
		"/dev/urandom": unix.LANDLOCK_ACCESS_FS_READ_FILE, "/dev/random": unix.LANDLOCK_ACCESS_FS_READ_FILE} {
		fd, err := unix.Open(path, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return err
		}
		rule := unix.LandlockPathBeneathAttr{Allowed_access: access, Parent_fd: int32(fd)}
		_, _, errno := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, ruleset, unix.LANDLOCK_RULE_PATH_BENEATH, uintptr(unsafe.Pointer(&rule)), 0, 0, 0)
		_ = unix.Close(fd)
		if errno != 0 {
			return errno
		}
	}
	_, _, errno = unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, ruleset, 0, 0)
	if errno != 0 {
		return errno
	}
	instructions := []unix.SockFilter{
		{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS},
		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, Jf: 1, K: unix.SYS_SOCKET},
		{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM)},
		{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ALLOW},
	}
	prog := unix.SockFprog{Len: uint16(len(instructions)), Filter: &instructions[0]}
	_, _, errno = unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, 0, uintptr(unsafe.Pointer(&prog)))
	if errno != 0 {
		return errno
	}
	return nil
}
