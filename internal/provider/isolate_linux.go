package provider

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

const isolatedRunner = "agent-workspace-provider-readonly"

type linuxIsolatedPolicy struct {
	ReadOnly  []string `json:"ro,omitempty"`
	ReadExec  []string `json:"rx,omitempty"`
	ReadWrite []string `json:"rw,omitempty"`
	Offline   bool     `json:"offline,omitempty"`
}

func isolatedCommand(path string, args, readOnly, writable, protected []string) *exec.Cmd {
	return linuxIsolatedCommand(path, args, readOnly, writable, false)
}

func piIsolatedCommand(path string, args, readOnly, writable, protected []string, home, authTarget string) *exec.Cmd {
	return linuxIsolatedCommand(path, args, readOnly, writable, false)
}

func piProbeIsolatedCommand(path string, args []string, dir, source string) *exec.Cmd {
	var readOnly []string
	if source != "" {
		readOnly = append(readOnly, source)
		for _, name := range []string{"settings.json", "models.json", "auth.json"} {
			if target, err := filepath.EvalSymlinks(filepath.Join(source, name)); err == nil {
				readOnly = append(readOnly, target)
			}
		}
	}
	return linuxIsolatedCommand(path, args, readOnly, []string{dir}, true)
}

func linuxIsolatedCommand(path string, args, readOnly, writable []string, offline bool) *exec.Cmd {
	installTrees, installFiles := isolatedInstallRoots(path)
	var policy linuxIsolatedPolicy
	policy.Offline = offline
	addUnique := func(dst *[]string, items ...string) {
		seen := make(map[string]bool, len(*dst)+len(items)*2)
		for _, existing := range *dst {
			seen[existing] = true
		}
		for _, item := range items {
			if item == "" {
				continue
			}
			for _, candidate := range []string{item, canonicalPath(item)} {
				if candidate != "" && !seen[candidate] {
					seen[candidate] = true
					*dst = append(*dst, candidate)
				}
			}
		}
	}
	addUnique(&policy.ReadWrite, writable...)
	addUnique(&policy.ReadExec, installTrees...)
	addUnique(&policy.ReadExec, installFiles...)
	addUnique(&policy.ReadOnly, readOnly...)

	encoded, err := json.Marshal(policy)
	if err != nil {
		encoded = []byte("{}")
	}
	return exec.Command("/proc/self/exe", append([]string{isolatedRunner, string(encoded), path}, args...)...)
}

func init() {
	if len(os.Args) < 4 || os.Args[1] != isolatedRunner {
		return
	}
	runtime.LockOSThread()
	var policy linuxIsolatedPolicy
	if json.Unmarshal([]byte(os.Args[2]), &policy) != nil || applyLinuxIsolation(policy) != nil {
		os.Exit(125)
	}
	_ = syscall.Exec(os.Args[3], os.Args[3:], os.Environ())
	os.Exit(126)
}

func applyLinuxIsolation(policy linuxIsolatedPolicy) error {
	abi, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if errno != 0 {
		return errno
	}
	const (
		fsRead = unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR
		fsExec = unix.LANDLOCK_ACCESS_FS_EXECUTE
		fsBaseWrite = unix.LANDLOCK_ACCESS_FS_WRITE_FILE |
			unix.LANDLOCK_ACCESS_FS_REMOVE_DIR | unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
			unix.LANDLOCK_ACCESS_FS_MAKE_CHAR | unix.LANDLOCK_ACCESS_FS_MAKE_DIR |
			unix.LANDLOCK_ACCESS_FS_MAKE_REG | unix.LANDLOCK_ACCESS_FS_MAKE_SOCK |
			unix.LANDLOCK_ACCESS_FS_MAKE_FIFO | unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK |
			unix.LANDLOCK_ACCESS_FS_MAKE_SYM
	)
	fsWrite := uint64(fsBaseWrite)
	if abi >= 2 {
		fsWrite |= unix.LANDLOCK_ACCESS_FS_REFER
	}
	if abi >= 3 {
		fsWrite |= unix.LANDLOCK_ACCESS_FS_TRUNCATE
	}
	handledFS := uint64(fsRead|fsExec) | fsWrite
	attrs := unix.LandlockRulesetAttr{
		Handled_access_fs: handledFS,
	}
	size := unsafe.Offsetof(attrs.Handled_access_net)
	if abi >= 4 {
		size = unsafe.Offsetof(attrs.Scoped)
		if policy.Offline {
			attrs.Handled_access_net = unix.LANDLOCK_ACCESS_NET_BIND_TCP | unix.LANDLOCK_ACCESS_NET_CONNECT_TCP
		}
	}
	ruleset, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attrs)), size, 0)
	if errno != 0 {
		return errno
	}
	defer unix.Close(int(ruleset))

	for _, root := range []string{"/usr", "/bin", "/sbin", "/lib", "/lib64", "/etc", "/proc", "/sys", "/run/systemd/resolve"} {
		if err := addLandlockPath(ruleset, root, fsRead|fsExec, handledFS, true); err != nil {
			return err
		}
	}
	if err := addLandlockPath(ruleset, "/dev", fsRead, handledFS, true); err != nil {
		return err
	}
	devWrite := uint64(unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_TRUNCATE)
	for _, dev := range []string{"/dev/null", "/dev/zero", "/dev/random", "/dev/urandom", "/dev/tty"} {
		if err := addLandlockPath(ruleset, dev, devWrite, handledFS, true); err != nil {
			return err
		}
	}
	for _, root := range policy.ReadExec {
		if err := addLandlockPath(ruleset, root, fsRead|fsExec, handledFS, true); err != nil {
			return err
		}
	}
	for _, root := range policy.ReadOnly {
		if err := addLandlockPath(ruleset, root, fsRead, handledFS, true); err != nil {
			return err
		}
	}
	for _, root := range policy.ReadWrite {
		if err := addLandlockPath(ruleset, root, fsRead|fsWrite, handledFS, false); err != nil {
			return err
		}
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return err
	}
	_, _, errno = unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, ruleset, 0, 0)
	if errno != 0 {
		return errno
	}
	return nil
}

func addLandlockPath(ruleset uintptr, path string, access, handledFS uint64, optional bool) error {
	if path == "" {
		return nil
	}
	fd, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		if optional && (errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ENOTDIR)) {
			return nil
		}
		return err
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		access &= unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_READ_FILE |
			unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_TRUNCATE
	}
	access &= handledFS
	if access == 0 {
		return nil
	}
	rule := unix.LandlockPathBeneathAttr{
		Allowed_access: access,
		Parent_fd:      int32(fd),
	}
	_, _, errno := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, ruleset, unix.LANDLOCK_RULE_PATH_BENEATH, uintptr(unsafe.Pointer(&rule)), 0, 0, 0)
	if errno != 0 {
		return errno
	}
	return nil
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
		if err := os.Symlink(target, filepath.Join(home, "auth.json")); err != nil {
			cleanup()
			return "", "", nil, err
		}
	}
	return home, target, cleanup, nil
}
