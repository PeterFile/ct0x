package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"time"
	"unsafe"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/localsandbox"
	"golang.org/x/sys/unix"
)

const (
	linuxCodexModeName        = "codex-code-mode-host"
	linuxCodexModeProgram     = "/.agent-workspace/codex-install/codex"
	linuxCodexModeTrampoline  = "/.agent-workspace/codex-install/" + linuxCodexModeName
	linuxCodexFixtureCA       = "/.agent-workspace/codex-fixture-ca.pem"
	linuxCodexModeEnvironment = "AW_CODEX_CODE_MODE_FD=3"
	linuxCodexModeWorkerArg   = "agent-workspace-codex-worker-with-code-mode"
	linuxCodexModeHelperArg   = "agent-workspace-codex-code-mode-worker"
	linuxCodexModeProbeArg    = "agent-workspace-codex-code-mode-probe"
	linuxCodexControlFD       = 3
	linuxCodexWorkerFD        = 4
	linuxCodexWorkerReadyFD   = 5
	linuxCodexModeReady       = 'H'
)

var linuxCodexModeUnavailable = domain.Problem{
	Code: domain.Unavailable, Message: "Linux 原生 Codex 安装或配套 Code Mode 工具宿主未通过核验",
}

type linuxCodexMode struct {
	linuxCodexInstallation
	launcher    string
	scratch     string
	controlEnd  *os.File
	workerEnd   *os.File
	readyReader *os.File
	readyWriter *os.File
	ready       atomic.Bool
}

type linuxCodexModeWorkerPlan struct {
	Program, Helper, Scratch              string
	ProgramFingerprint, HelperFingerprint string
}

func prepareLinuxCodexMode(ctx context.Context, binary domain.ProviderSelection, workerHome, installDir string, protected []string) (*linuxCodexMode, error) {
	installation, err := linuxCodexModeFiles(ctx, binary.Path, binary.Version)
	if err != nil {
		return nil, err
	}
	installation, err = installation.stage(ctx, installDir, protected)
	if err != nil {
		return nil, err
	}
	launcher, err := os.Executable()
	if err != nil {
		return nil, err
	}
	launcher, err = filepath.EvalSymlinks(launcher)
	if err != nil {
		return nil, err
	}
	scratch := filepath.Join(workerHome, "code-mode")
	if err := os.Mkdir(scratch, 0700); err != nil {
		return nil, err
	}
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	mode := &linuxCodexMode{
		linuxCodexInstallation: installation, launcher: launcher, scratch: scratch,
		controlEnd: os.NewFile(uintptr(fds[0]), "codex-code-mode-control"),
		workerEnd:  os.NewFile(uintptr(fds[1]), "codex-code-mode-worker"),
	}
	mode.readyReader, mode.readyWriter, err = os.Pipe()
	if err != nil {
		mode.close()
		return nil, err
	}
	return mode, nil
}

func (mode *linuxCodexMode) workerCommand(spec *localsandbox.Spec) (string, []string, error) {
	if !mode.current() {
		return "", nil, executableChanged
	}
	data, err := mode.workerPlan(spec, mode.scratch)
	return mode.launcher, []string{linuxCodexModeWorkerArg, string(data)}, err
}

func (install linuxCodexInstallation) workerPlan(spec *localsandbox.Spec, scratch string) ([]byte, error) {
	spec.AuxiliaryExecutables = []string{install.main.path, install.helper.path}
	spec.IsolateCompanion = true
	return json.Marshal(linuxCodexModeWorkerPlan{
		Program: install.main.path, Helper: install.helper.path, Scratch: scratch,
		ProgramFingerprint: install.main.fingerprint(), HelperFingerprint: install.helper.fingerprint(),
	})
}

func (mode *linuxCodexMode) waitReady(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := readLinuxCodexModeReady(ctx, mode.readyReader); err != nil {
		return linuxCodexModeUnavailable
	}
	mode.ready.Store(true)
	return nil
}

func (mode *linuxCodexMode) close() {
	for _, file := range []*os.File{mode.controlEnd, mode.workerEnd, mode.readyReader, mode.readyWriter} {
		if file != nil {
			_ = file.Close()
		}
	}
}

func init() {
	if os.Args[0] == linuxCodexModeTrampoline {
		if relayLinuxCodexMode() != nil {
			os.Exit(125)
		}
		os.Exit(0)
	}
	if len(os.Args) != 3 || (os.Args[1] != linuxCodexModeWorkerArg && os.Args[1] != linuxCodexModeHelperArg &&
		os.Args[1] != linuxCodexModeProbeArg) {
		return
	}
	var plan linuxCodexModeWorkerPlan
	if json.Unmarshal([]byte(os.Args[2]), &plan) != nil {
		os.Exit(125)
	}
	var err error
	switch os.Args[1] {
	case linuxCodexModeWorkerArg:
		err = runLinuxCodexModeWorker(plan)
	case linuxCodexModeProbeArg:
		err = runLinuxCodexModeProbe(plan)
	default:
		err = runLinuxCodexModeHelper(plan)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "Linux Codex Code Mode 工具宿主未能完成")
		os.Exit(125)
	}
	os.Exit(0)
}

func relayLinuxCodexMode() error {
	if len(os.Args) != 3 || os.Args[1] != "--listen" || os.Args[2] != "grpc+stdio://" ||
		os.Getenv("AW_CODEX_CODE_MODE_FD") != "3" {
		return domain.Forbidden
	}
	os.Clearenv()
	file := os.NewFile(linuxCodexControlFD, "codex-code-mode")
	conn, err := net.FileConn(file)
	_ = file.Close()
	if err != nil {
		return err
	}
	defer conn.Close()
	peer, ok := conn.(*net.UnixConn)
	if !ok {
		return domain.Forbidden
	}
	go func() {
		_, _ = io.Copy(peer, os.Stdin)
		_ = peer.CloseWrite()
	}()
	_, err = io.Copy(os.Stdout, peer)
	return err
}

func checkLinuxCodexModeWorker(plan linuxCodexModeWorkerPlan) error {
	nnp, err := unix.PrctlRetInt(unix.PR_GET_NO_NEW_PRIVS, 0, 0, 0, 0)
	if os.Getppid() != 1 || err != nil || nnp != 1 {
		return domain.Forbidden
	}
	for _, entry := range []struct{ path, fingerprint string }{
		{plan.Program, plan.ProgramFingerprint}, {plan.Helper, plan.HelperFingerprint},
	} {
		file, err := executableStat(entry.path)
		if err != nil || file.fingerprint() != entry.fingerprint {
			return *executableChanged
		}
	}
	return nil
}

func linuxCodexModeHelperCommand(launcher, scratch string, peer, ready *os.File) *exec.Cmd {
	helper := exec.Command(launcher, linuxCodexModeHelperArg, os.Args[2])
	helper.Dir = scratch
	helper.Env = []string{"PATH=", "LC_ALL=C", "HOME=" + scratch, "TMPDIR=" + scratch, "CODEX_HOME=" + scratch}
	helper.Stdin, helper.Stdout, helper.Stderr = peer, peer, os.Stderr
	helper.ExtraFiles = []*os.File{ready}
	return helper
}

func awaitLinuxCodexModeHelper(ctx context.Context, helper *exec.Cmd, ready *os.File, plan linuxCodexModeWorkerPlan) error {
	if err := readLinuxCodexModeReady(ctx, ready); err != nil {
		return err
	}
	program, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", helper.Process.Pid))
	if err != nil || program != plan.Helper {
		return linuxCodexModeUnavailable
	}
	return nil
}

func runLinuxCodexModeWorker(plan linuxCodexModeWorkerPlan) error {
	if err := checkLinuxCodexModeWorker(plan); err != nil {
		return err
	}
	workerReady := os.NewFile(linuxCodexWorkerReadyFD, "codex-worker-ready")
	unix.CloseOnExec(linuxCodexWorkerReadyFD)
	defer workerReady.Close()
	peer := os.NewFile(linuxCodexWorkerFD, "codex-code-mode")
	unix.CloseOnExec(linuxCodexWorkerFD)
	defer peer.Close()

	launcher, err := os.Executable()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	if err := probeLinuxCodexModeHelper(ctx, launcher, plan); err != nil {
		return err
	}
	readyRead, readyWrite, err := os.Pipe()
	if err != nil {
		return err
	}
	defer readyRead.Close()
	defer readyWrite.Close()
	helper := linuxCodexModeHelperCommand(launcher, plan.Scratch, peer, readyWrite)
	if err := helper.Start(); err != nil {
		return err
	}
	_ = readyWrite.Close()
	_ = peer.Close()
	helperDone := make(chan error, 1)
	go func() { helperDone <- helper.Wait() }()
	defer helper.Process.Kill()

	if err := awaitLinuxCodexModeHelper(ctx, helper, readyRead, plan); err != nil {
		return err
	}
	worker := exec.Command(plan.Program, "exec-server", "--listen", "stdio")
	worker.Stdin, worker.Stdout, worker.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := worker.Start(); err != nil {
		return err
	}
	workerDone := make(chan error, 1)
	go func() { workerDone <- worker.Wait() }()
	defer worker.Process.Kill()
	select {
	case <-helperDone:
		return linuxCodexModeUnavailable
	case <-workerDone:
		return linuxCodexModeUnavailable
	default:
	}
	if _, err := workerReady.Write([]byte{linuxCodexModeReady}); err != nil {
		return err
	}
	_ = workerReady.Close()
	select {
	case err := <-helperDone:
		return err
	case err := <-workerDone:
		return err
	}
}

func readLinuxCodexModeReady(ctx context.Context, file *os.File) error {
	deadline, ok := ctx.Deadline()
	if !ok {
		return domain.Invalid
	}
	if err := file.SetReadDeadline(deadline); err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(file, 2))
	if err != nil {
		return err
	}
	if len(data) != 1 || data[0] != linuxCodexModeReady {
		return linuxCodexModeUnavailable
	}
	return ctx.Err()
}

func runLinuxCodexModeHelper(plan linuxCodexModeWorkerPlan) error {
	runtime.LockOSThread()
	ready := os.NewFile(3, "codex-helper-ready")
	unix.CloseOnExec(3)
	defer ready.Close()
	if err := restrictLinuxCodexModeHelper(plan); err != nil {
		return err
	}
	if _, err := ready.Write([]byte{linuxCodexModeReady}); err != nil {
		return err
	}
	err := unix.Exec(plan.Helper, []string{plan.Helper, "--listen", "grpc+stdio://"}, os.Environ())
	_, _ = ready.Write([]byte{'F'})
	return err
}

func restrictLinuxCodexModeHelper(plan linuxCodexModeWorkerPlan) error {
	attrs := unix.LandlockRulesetAttr{
		Handled_access_fs:  nativeControlDirExec | nativeControlDirWrite | unix.LANDLOCK_ACCESS_FS_MAKE_CHAR | unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK,
		Handled_access_net: unix.LANDLOCK_ACCESS_NET_BIND_TCP | unix.LANDLOCK_ACCESS_NET_CONNECT_TCP,
	}
	ruleset, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attrs)), unsafe.Offsetof(attrs.Scoped), 0)
	if errno != 0 {
		return errno
	}
	defer unix.Close(int(ruleset))
	for _, entry := range []struct {
		path   string
		access uint64
	}{
		{plan.Helper, nativeControlFileExec},
		{plan.Scratch, nativeControlDirRead | nativeControlDirWrite},
		{"/dev/null", nativeControlFileRead | unix.LANDLOCK_ACCESS_FS_WRITE_FILE},
		{"/dev/random", nativeControlFileRead}, {"/dev/urandom", nativeControlFileRead},
	} {
		if err := nativeControlFileRule(ruleset, entry.path, entry.access); err != nil {
			return err
		}
	}
	if _, _, errno := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, ruleset, 0, 0); errno != 0 {
		return errno
	}
	instructions := []unix.SockFilter{
		{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS},
		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, Jf: 1, K: unix.SYS_SOCKET},
		{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM)},
		{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ALLOW},
	}
	program := unix.SockFprog{Len: uint16(len(instructions)), Filter: &instructions[0]}
	_, _, errno = unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, 0, uintptr(unsafe.Pointer(&program)))
	runtime.KeepAlive(instructions)
	if errno != 0 {
		return errno
	}
	return nil
}
