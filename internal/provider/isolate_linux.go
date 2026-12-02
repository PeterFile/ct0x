package provider

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

const isolatedRunner = "agent-workspace-provider-readonly"

func isolatedCommand(path string, args, writable, protected []string) *exec.Cmd {
	roots, _ := json.Marshal(writable)
	return exec.Command("/proc/self/exe", append([]string{isolatedRunner, string(roots), path}, args...)...)
}

func init() {
	if len(os.Args) < 4 || os.Args[1] != isolatedRunner {
		return
	}
	runtime.LockOSThread()
	var roots []string
	if json.Unmarshal([]byte(os.Args[2]), &roots) != nil || mountPiAuth() != nil || restrictWrites(roots) != nil {
		os.Exit(125)
	}
	_ = syscall.Exec(os.Args[3], os.Args[3:], os.Environ())
	os.Exit(126)
}

func restrictWrites(roots []string) error {
	const access = unix.LANDLOCK_ACCESS_FS_WRITE_FILE |
		unix.LANDLOCK_ACCESS_FS_REMOVE_DIR | unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
		unix.LANDLOCK_ACCESS_FS_MAKE_CHAR | unix.LANDLOCK_ACCESS_FS_MAKE_DIR |
		unix.LANDLOCK_ACCESS_FS_MAKE_REG | unix.LANDLOCK_ACCESS_FS_MAKE_SOCK |
		unix.LANDLOCK_ACCESS_FS_MAKE_FIFO | unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK |
		unix.LANDLOCK_ACCESS_FS_MAKE_SYM | unix.LANDLOCK_ACCESS_FS_REFER | unix.LANDLOCK_ACCESS_FS_TRUNCATE
	rules := struct{ access uint64 }{access}
	fd, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&rules)), unsafe.Sizeof(rules), 0)
	if errno != 0 {
		return errno
	}
	defer unix.Close(int(fd))
	for _, root := range roots {
		parent, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
		if err != nil {
			return err
		}
		rule := [12]byte{}
		*(*uint64)(unsafe.Pointer(&rule[0])) = access
		*(*int32)(unsafe.Pointer(&rule[8])) = int32(parent)
		_, _, errno := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, fd, unix.LANDLOCK_RULE_PATH_BENEATH, uintptr(unsafe.Pointer(&rule)), 0, 0, 0)
		unix.Close(parent)
		if errno != 0 {
			return errno
		}
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return err
	}
	_, _, errno = unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, fd, 0, 0)
	if errno != 0 {
		return errno
	}
	return nil
}

func piProbeIsolatedCommand(path string, args []string, dir string) *exec.Cmd {
	return isolatedCommand(path, args, []string{dir}, nil)
}

func preparePiHome(dir, source string) (string, string, func(), error) {
	target, err := filepath.EvalSymlinks(filepath.Join(source, "auth.json"))
	if err != nil && !os.IsNotExist(err) {
		return "", "", nil, err
	}
	home := filepath.Join(dir, "pi-home")
	if err := os.Mkdir(home, 0700); err != nil {
		return "", "", nil, err
	}
	cleanup := func() { os.RemoveAll(home) }
	if target != "" {
		if err := os.WriteFile(filepath.Join(home, "auth.json"), nil, 0400); err != nil {
			cleanup()
			return "", "", nil, err
		}
	}
	return home, target, cleanup, nil
}

func piIsolatedCommand(path string, args, writable, protected []string, home, authTarget string) *exec.Cmd {
	cmd := isolatedCommand(path, args, writable, protected)
	if authTarget == "" {
		return cmd
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:  unix.CLONE_NEWUSER | unix.CLONE_NEWNS,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}},
	}
	cmd.Env = append(os.Environ(), "AW_PRIVATE_MOUNT_SOURCE="+authTarget, "AW_PRIVATE_MOUNT_TARGET="+filepath.Join(home, "auth.json"))
	return cmd
}

func mountPiAuth() error {
	source, target := os.Getenv("AW_PRIVATE_MOUNT_SOURCE"), os.Getenv("AW_PRIVATE_MOUNT_TARGET")
	if source == "" || target == "" {
		return nil
	}
	os.Unsetenv("AW_PRIVATE_MOUNT_SOURCE")
	os.Unsetenv("AW_PRIVATE_MOUNT_TARGET")
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		return err
	}
	if err := unix.Mount(source, target, "", unix.MS_BIND, ""); err != nil {
		return err
	}
	return unix.Mount("", target, "", unix.MS_BIND|unix.MS_REMOUNT|unix.MS_RDONLY, "")
}
