package provider

import (
	"context"
	"debug/elf"
	"encoding/json"
	"errors"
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
	linuxCodexControlFD       = 3
	linuxCodexWorkerFD        = 4
	linuxCodexWorkerReadyFD   = 5
	linuxCodexModeReady       = 'H'
)

var linuxCodexModeUnavailable = domain.Problem{
	Code: domain.Unavailable, Message: "Linux 原生 Codex 需要同版本安装自带的 Code Mode 工具宿主",
}

var linuxCodexModeDigests = map[string][2]string{
	"amd64": {
		"ad83b94c093f0cdd8176a6bc8005a461bdf23a759863e157d40f562b8a9d664d",
		"1800682c85429ff546b23a1aa96b5c1405fe74ac6743690d89d6dc5cfaf3b4f1",
	},
	"arm64": {
		"28c24ad7fb3bf29c95cd66a12e72d2219f06170efefae8b02002ceb50e2866b9",
		"1d3fe18a94191af82b5d58af3441b04016f8256501f309388f2a05a011b90bd7",
	},
}

type linuxCodexMode struct {
	main, helper executableFile
	launcher     string
	scratch      string
	controlEnd   *os.File
	workerEnd    *os.File
	readyReader  *os.File
	readyWriter  *os.File
	ready        atomic.Bool
}

type linuxCodexModeWorkerPlan struct {
	Program, Helper, Scratch              string
	ProgramFingerprint, HelperFingerprint string
}

func prepareLinuxCodexMode(ctx context.Context, binary, workerHome string) (*linuxCodexMode, error) {
	main, helper, err := linuxCodexModeFiles(ctx, binary)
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
		main: main, helper: helper, launcher: launcher, scratch: scratch,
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

func linuxCodexModeFiles(ctx context.Context, binary string) (executableFile, executableFile, error) {
	var none executableFile
	digests, known := linuxCodexModeDigests[runtime.GOARCH]
	if !known {
		return none, none, linuxCodexModeUnavailable
	}
	main, err := linuxCodexModeExecutable(binary)
	if err != nil {
		return none, none, linuxCodexModeUnavailable
	}
	bin := filepath.Dir(binary)
	bundle := filepath.Dir(bin)
	helperPath := filepath.Join(bundle, "codex-resources", linuxCodexModeName)
	if _, err := os.Lstat(helperPath); errors.Is(err, os.ErrNotExist) {
		helperPath = filepath.Join(bin, linuxCodexModeName)
	}
	helper, err := linuxCodexModeExecutable(helperPath)
	if err != nil {
		return none, none, linuxCodexModeUnavailable
	}
	for _, path := range []string{bundle, bin, filepath.Dir(helperPath)} {
		var stat unix.Stat_t
		if err := unix.Lstat(path, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFDIR ||
			stat.Mode&0022 != 0 || (stat.Uid != 0 && stat.Uid != uint32(os.Geteuid())) {
			return none, none, linuxCodexModeUnavailable
		}
	}
	if !linuxCodexModeELF(main.path) || !linuxCodexModeELF(helper.path) {
		return none, none, linuxCodexModeUnavailable
	}
	for index, file := range [2]executableFile{main, helper} {
		binding := executableBinding{files: []executableFile{file}}
		if binding.digest(ctx) != digests[index] {
			return none, none, linuxCodexModeUnavailable
		}
	}
	return main, helper, nil
}

func linuxCodexModeELF(path string) bool {
	machine := map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64}[runtime.GOARCH]
	file, err := elf.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	if machine == elf.EM_NONE || file.Machine != machine || file.Class != elf.ELFCLASS64 {
		return false
	}
	for _, program := range file.Progs {
		if program.Type == elf.PT_INTERP {
			return false
		}
	}
	return true
}

func linuxCodexModeExecutable(path string) (executableFile, error) {
	if err := nativeControlCheckCanonical(path); err != nil {
		return executableFile{}, err
	}
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG ||
		st.Mode&0111 == 0 || st.Mode&0022 != 0 || (st.Uid != 0 && st.Uid != uint32(os.Geteuid())) {
		return executableFile{}, linuxCodexModeUnavailable
	}
	return executableFileFromStat(path, st), nil
}

func (mode *linuxCodexMode) workerCommand(spec *localsandbox.Spec) (string, []string, error) {
	spec.AuxiliaryExecutables = []string{mode.main.path, mode.helper.path}
	spec.IsolateCompanion = true
	data, err := json.Marshal(linuxCodexModeWorkerPlan{
		Program: mode.main.path, Helper: mode.helper.path, Scratch: mode.scratch,
		ProgramFingerprint: mode.main.fingerprint(), HelperFingerprint: mode.helper.fingerprint(),
	})
	return mode.launcher, []string{linuxCodexModeWorkerArg, string(data)}, err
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
	if len(os.Args) != 3 || (os.Args[1] != linuxCodexModeWorkerArg && os.Args[1] != linuxCodexModeHelperArg) {
		return
	}
	var plan linuxCodexModeWorkerPlan
	if json.Unmarshal([]byte(os.Args[2]), &plan) != nil {
		os.Exit(125)
	}
	var err error
	if os.Args[1] == linuxCodexModeWorkerArg {
		err = runLinuxCodexModeWorker(plan)
	} else {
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

func runLinuxCodexModeWorker(plan linuxCodexModeWorkerPlan) error {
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
	readyRead, readyWrite, err := os.Pipe()
	if err != nil {
		return err
	}
	defer readyRead.Close()
	defer readyWrite.Close()
	helper := exec.Command(launcher, linuxCodexModeHelperArg, os.Args[2])
	helper.Dir = plan.Scratch
	helper.Env = []string{"PATH=", "LC_ALL=C", "HOME=" + plan.Scratch, "TMPDIR=" + plan.Scratch, "CODEX_HOME=" + plan.Scratch}
	helper.Stdin, helper.Stdout, helper.Stderr = peer, peer, os.Stderr
	helper.ExtraFiles = []*os.File{readyWrite}
	if err := helper.Start(); err != nil {
		return err
	}
	_ = readyWrite.Close()
	_ = peer.Close()
	helperDone := make(chan error, 1)
	go func() { helperDone <- helper.Wait() }()
	defer helper.Process.Kill()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	if err := readLinuxCodexModeReady(ctx, readyRead); err != nil {
		return err
	}
	program, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", helper.Process.Pid))
	if err != nil || program != plan.Helper {
		return linuxCodexModeUnavailable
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
