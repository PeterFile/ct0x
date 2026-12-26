package localsandbox

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	minimumLandlockABI = 4
	fileRead           = unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_EXECUTE
	directoryRead      = fileRead | unix.LANDLOCK_ACCESS_FS_READ_DIR
	fileWrite          = unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_TRUNCATE
	directoryWrite     = fileWrite | unix.LANDLOCK_ACCESS_FS_REMOVE_DIR | unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
		unix.LANDLOCK_ACCESS_FS_MAKE_DIR | unix.LANDLOCK_ACCESS_FS_MAKE_REG | unix.LANDLOCK_ACCESS_FS_MAKE_FIFO |
		unix.LANDLOCK_ACCESS_FS_MAKE_SYM | unix.LANDLOCK_ACCESS_FS_REFER
)

func init() {
	if len(os.Args) < 3 || os.Args[0] != helperPath || os.Args[1] != helperArg {
		return
	}
	runtime.LockOSThread()
	if err := runHelper(); err != nil {
		if failure, ok := err.(*exec.ExitError); ok && failure.ExitCode() > 0 {
			os.Exit(failure.ExitCode())
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(127)
	}
	os.Exit(0)
}

func runHelper() error {
	fd, err := helperDescriptor()
	if err != nil {
		return err
	}
	unix.CloseOnExec(fd)
	defer unix.Close(fd)
	if os.Getppid() != 1 || os.Getpid() <= 1 {
		return fmt.Errorf("受信启动器没有运行在沙箱 PID 命名空间中")
	}
	pidfd, err := unix.PidfdOpen(1, 0)
	if err != nil {
		return err
	}
	unix.CloseOnExec(pidfd)
	defer unix.Close(pidfd)
	pidns, err := namespaceInode("/proc/self/ns/pid")
	if err != nil {
		return err
	}
	netns, err := namespaceInode("/proc/self/ns/net")
	if err != nil {
		return err
	}
	var plan launchPlan
	if err := json.Unmarshal([]byte(os.Args[3]), &plan); err != nil {
		return err
	}
	working := plan.WorkingDirectory
	working.Path = "."
	if err := working.check(true); err != nil {
		return err
	}
	receipt := Receipt{PIDNamespace: pidns, NetworkNamespace: netns}
	if plan.Terminal != nil {
		return runTerminalHelper(fd, pidfd, plan, receipt)
	}
	return runPolicyHelper(fd, pidfd, plan, receipt, nil)
}

func runPolicyHelper(fd, pidfd int, plan launchPlan, receipt Receipt, startTerminal func(*exec.Cmd) error) error {
	abi, err := installLandlock(plan)
	if err != nil {
		return err
	}
	var relay *privateLoopbackServer
	if plan.Relay != nil {
		relay, err = startPrivateLoopback(*plan.Relay)
		if err != nil {
			return err
		}
		defer relay.close()
	}
	if err := installWorkerIPC(workerIPCPolicy{privateLoopback: plan.Relay != nil, isolateCompanion: plan.IsolateCompanion}); err != nil {
		return err
	}
	receipt.LandlockABI = abi
	env, err := authorizeHelper(fd, pidfd, receipt)
	if err != nil {
		return err
	}
	if relay != nil && plan.Relay.EnvFile != "" {
		if len(env) != 0 {
			return fmt.Errorf("内核沙箱收到两个启动环境")
		}
		env, err = privateLoopbackEnv(*plan.Relay)
		if err != nil {
			return err
		}
	}
	cmd := exec.Command(os.Args[4], os.Args[5:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(), env...)
	if startTerminal != nil {
		return startTerminal(cmd)
	}
	if relay == nil {
		return unix.Exec(os.Args[4], os.Args[4:], cmd.Environ())
	}
	if count := plan.Relay.InheritedFDs; count > 0 {
		nullFile, openErr := os.Open(os.DevNull)
		if openErr != nil {
			return openErr
		}
		cmd.ExtraFiles = make([]*os.File, 0, count+1)
		cmd.ExtraFiles = append(cmd.ExtraFiles, nullFile)
		for i := 0; i < count; i++ {
			cmd.ExtraFiles = append(cmd.ExtraFiles, os.NewFile(uintptr(4+i), "inherited-fd"))
		}
	}
	startErr := cmd.Start()
	for _, f := range cmd.ExtraFiles {
		_ = f.Close()
	}
	if startErr != nil {
		return startErr
	}
	return cmd.Wait()
}

func authorizeHelper(fd, pidfd int, receipt Receipt) ([]string, error) {
	data, err := json.Marshal(receipt)
	if err != nil {
		return nil, err
	}
	if _, err := unix.SendmsgN(fd, data, unix.UnixRights(pidfd), nil, unix.MSG_NOSIGNAL); err != nil {
		return nil, err
	}
	var permit [maxPermitBytes]byte
	n, _, flags, _, err := unix.Recvmsg(fd, permit[:], nil, 0)
	if err != nil {
		return nil, err
	}
	if n == 0 || permit[0] != permitByte || flags&(unix.MSG_TRUNC|unix.MSG_CTRUNC) != 0 {
		return nil, fmt.Errorf("内核沙箱启动前已撤回放行")
	}
	var env []string
	if n > 1 && json.Unmarshal(permit[1:n], &env) != nil {
		return nil, fmt.Errorf("内核沙箱启动环境无效")
	}
	return env, nil
}

func installLandlock(plan launchPlan) (int, error) {
	version, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if errno != 0 {
		return 0, fmt.Errorf("%w: Landlock: %w", ErrUnavailable, errno)
	}
	if version < minimumLandlockABI || plan.Relay != nil && version < 6 {
		return 0, fmt.Errorf("%w: Landlock ABI %d 低于 %d", ErrUnavailable, version, minimumLandlockABI)
	}
	attrs := unix.LandlockRulesetAttr{
		Handled_access_fs:  directoryRead | directoryWrite | unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK | unix.LANDLOCK_ACCESS_FS_MAKE_CHAR | unix.LANDLOCK_ACCESS_FS_MAKE_SOCK,
		Handled_access_net: unix.LANDLOCK_ACCESS_NET_BIND_TCP | unix.LANDLOCK_ACCESS_NET_CONNECT_TCP,
	}
	if plan.Relay != nil {
		attrs.Handled_access_net = 0
	}
	size := unsafe.Offsetof(attrs.Scoped)
	if version >= 5 {
		attrs.Handled_access_fs |= unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
	}
	if version >= 6 {
		attrs.Scoped = unix.LANDLOCK_SCOPE_ABSTRACT_UNIX_SOCKET | unix.LANDLOCK_SCOPE_SIGNAL
		size += unsafe.Sizeof(attrs.Scoped)
	}
	if version >= 9 {
		attrs.Handled_access_fs |= unix.LANDLOCK_ACCESS_FS_RESOLVE_UNIX
	}
	if version >= 10 && plan.Relay == nil {
		attrs.Handled_access_net |= unix.LANDLOCK_ACCESS_NET_BIND_UDP | unix.LANDLOCK_ACCESS_NET_CONNECT_SEND_UDP
	}
	ruleset, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attrs)), size, 0)
	if errno != 0 {
		return 0, errno
	}
	defer unix.Close(int(ruleset))

	read := uint64(directoryRead)
	if plan.RestrictExecutables {
		read &^= unix.LANDLOCK_ACCESS_FS_EXECUTE
	}
	for _, root := range plan.Roots {
		if err := root.check(true); err != nil {
			return 0, err
		}
		access := read
		if root.Write {
			access |= directoryWrite
		}
		if err := landlockRule(ruleset, root.Path, access); err != nil {
			return 0, err
		}
	}
	if err := plan.Executable.check(false); err != nil {
		return 0, err
	}
	if err := landlockRule(ruleset, plan.Executable.Path, fileRead); err != nil {
		return 0, err
	}
	for _, tool := range plan.AuxiliaryExecutables {
		if err := tool.checkReadOnly(false); err != nil {
			return 0, err
		}
		if err := landlockRule(ruleset, tool.Path, fileRead); err != nil {
			return 0, err
		}
	}
	if err := landlockRule(ruleset, plan.Scratch, read|directoryWrite); err != nil {
		return 0, err
	}
	for _, marker := range plan.ReadOnlyFiles {
		if err := marker.checkReadOnly(false); err != nil {
			return 0, err
		}
	}
	for _, bound := range plan.ReadOnlyBinds {
		if err := (bindRoot{Path: bound.Target, Device: bound.Device, Inode: bound.Inode}).checkReadOnly(false); err != nil {
			return 0, err
		}
	}
	if view := plan.WorktreeGit; view != nil {
		if err := view.Directory.checkReadOnly(true); err != nil {
			return 0, err
		}
		if err := view.Marker.checkReadOnly(false); err != nil {
			return 0, err
		}
		if err := landlockRule(ruleset, view.Directory.Path, unix.LANDLOCK_ACCESS_FS_READ_DIR|unix.LANDLOCK_ACCESS_FS_READ_FILE); err != nil {
			return 0, err
		}
	}
	for _, path := range plan.ReadFiles {
		if err := landlockRule(ruleset, path, unix.LANDLOCK_ACCESS_FS_READ_FILE); err != nil {
			return 0, err
		}
	}
	for _, path := range []string{"/dev/null", "/dev/zero", "/dev/random", "/dev/urandom", "/dev/tty"} {
		if err := landlockRule(ruleset, path, unix.LANDLOCK_ACCESS_FS_READ_FILE|fileWrite); err != nil {
			return 0, err
		}
	}
	if plan.Relay != nil {
		if version >= 9 {
			if err := landlockRule(ruleset, loopbackSocketPath, unix.LANDLOCK_ACCESS_FS_RESOLVE_UNIX); err != nil {
				return 0, err
			}
		}
		var proc unix.Statfs_t
		if err := unix.Statfs("/proc", &proc); err != nil {
			return 0, err
		}
		if proc.Type != unix.PROC_SUPER_MAGIC || proc.Flags&unix.ST_RDONLY == 0 {
			return 0, fmt.Errorf("私有回环要求只读 PID 命名空间 procfs")
		}
		if err := landlockRule(ruleset, "/proc", unix.LANDLOCK_ACCESS_FS_READ_DIR|unix.LANDLOCK_ACCESS_FS_READ_FILE); err != nil {
			return 0, err
		}
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return 0, err
	}
	if _, _, errno := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, ruleset, 0, 0); errno != 0 {
		return 0, errno
	}
	return int(version), nil
}

func (r bindRoot) checkReadOnly(directory bool) error {
	if err := r.check(directory); err != nil {
		return err
	}
	var mount unix.Statfs_t
	if err := unix.Statfs(r.Path, &mount); err != nil {
		return err
	}
	if mount.Flags&unix.ST_RDONLY == 0 {
		return fmt.Errorf("未取得只读路径的内核挂载回执")
	}
	return nil
}

func landlockRule(ruleset uintptr, path string, access uint64) error {
	fd, err := unix.Open(path, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	rule := unix.LandlockPathBeneathAttr{Allowed_access: access, Parent_fd: int32(fd)}
	if _, _, errno := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, ruleset, unix.LANDLOCK_RULE_PATH_BENEATH, uintptr(unsafe.Pointer(&rule)), 0, 0, 0); errno != 0 {
		return fmt.Errorf("Landlock 授权 %s: %w", path, errno)
	}
	return nil
}
