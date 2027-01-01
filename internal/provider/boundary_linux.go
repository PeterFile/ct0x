//go:build linux

package provider

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"

	"agentworkspace/internal/domain"
)

const boundaryRunner = "agent-workspace-provider-boundary"

type linuxBoundaryPolicy struct {
	Session    bool                  `json:"session,omitempty"`
	GateFD     int                   `json:"gate_fd,omitempty"`
	LockParent string                `json:"lock_parent,omitempty"`
	ReadOnly   []string              `json:"ro,omitempty"`
	ReadExec   []string              `json:"rx,omitempty"`
	ReadWrite  []string              `json:"rw,omitempty"`
	Markers    []linuxWorktreeMarker `json:"markers,omitempty"`
}

type linuxWorktreeMarker struct {
	Path   string
	Device uint64
	Inode  uint64
}

func boundaryLandlockABI() int {
	abi, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if errno != 0 {
		return 0
	}
	return int(abi)
}

func osBoundaryCapability() (domain.BoundaryEnforcement, string) {
	if boundaryLandlockABI() >= 3 {
		return domain.BoundaryEnforced, ""
	}
	return domain.BoundaryUnavailable, "当前 Linux 内核缺少 Landlock ABI 3 或更高版本的文件隔离能力"
}

func init() {
	if len(os.Args) < 4 || os.Args[1] != boundaryRunner {
		return
	}
	runtime.LockOSThread()
	var policy linuxBoundaryPolicy
	if json.Unmarshal([]byte(os.Args[2]), &policy) != nil || applyLinuxBoundary(policy) != nil {
		os.Exit(125)
	}
	if policy.Session && (os.Getpid() != 2 || os.Getppid() != 1) {
		os.Exit(125)
	}
	if policy.GateFD != 0 && !allowBoundaryWorker(policy.GateFD) {
		os.Exit(125)
	}
	_ = syscall.Exec(os.Args[3], os.Args[3:], os.Environ())
	os.Exit(126)
}

func linuxUserReadTrees() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	relatives := []string{
		".local/bin", ".local/lib", ".local/share/fnm", ".local/share/mise", ".local/share/pnpm",
		".config/nvm",
		".nvm",
		".volta",
		".asdf",
		".fnm",
		".cargo",
		".bun",
		".deno",
		".npm",
		".cache",
		".agents",
	}
	var out []string
	for _, rel := range relatives {
		p := filepath.Join(home, rel)
		if _, err := os.Stat(p); err == nil {
			out = append(out, expandBoundaryPath(p)...)
		}
	}
	return out
}

func expandLandlockExcluding(root string, excluded []string) []string {
	if root == "" {
		return nil
	}
	if !boundaryContainsAny(root, excluded) {
		return []string{root}
	}
	for _, ex := range excluded {
		if ex == root {
			return nil
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []string
	for _, entry := range entries {
		child := filepath.Join(root, entry.Name())
		if entry.Type()&os.ModeSymlink != 0 || boundaryContainedByAny(child, excluded) {
			continue
		}
		if boundaryContainsAny(child, excluded) {
			out = append(out, expandLandlockExcluding(child, excluded)...)
		} else {
			out = append(out, child)
		}
	}
	return out
}

func appendUniquePaths(dst *[]string, items ...string) {
	seen := make(map[string]bool, len(*dst)+len(items))
	for _, existing := range *dst {
		seen[existing] = true
	}
	for _, item := range items {
		if item != "" && !seen[item] {
			seen[item] = true
			*dst = append(*dst, item)
		}
	}
}

func applyOSBoundary(cmd *exec.Cmd, spec normalizedBoundary, policyDir string) (boundaryResult, error) {
	if enforcement, reason := osBoundaryCapability(); enforcement != domain.BoundaryEnforced {
		return boundaryResult{Enforcement: enforcement, Reason: reason}, nil
	}

	denyHost := spec.denyHostRepo()
	var readForbidden []string
	readForbidden = append(readForbidden, spec.dataDirPaths...)
	if denyHost {
		readForbidden = append(readForbidden, spec.hostRepoPaths...)
	}
	writeForbidden := append(slices.Clone(readForbidden), spec.protectedHomes...)

	var policy linuxBoundaryPolicy

	for _, sys := range []string{"/usr", "/bin", "/sbin", "/lib", "/lib64", "/etc", "/proc", "/sys", "/run/systemd/resolve", "/opt"} {
		if !boundaryContainsAny(sys, readForbidden) && !boundaryContainsAny(sys, spec.protectedHomes) {
			appendUniquePaths(&policy.ReadExec, sys)
		}
	}
	for _, tool := range linuxUserReadTrees() {
		if !boundaryContainsAny(tool, readForbidden) && !boundaryContainedByAny(tool, readForbidden) && !boundaryContainsAny(tool, spec.protectedHomes) && !boundaryContainedByAny(tool, spec.protectedHomes) {
			appendUniquePaths(&policy.ReadExec, tool)
		}
	}
	for _, tree := range spec.installTrees {
		if !boundaryContainsAny(tree, readForbidden) && !boundaryContainedByAny(tree, readForbidden) && !boundaryContainsAny(tree, spec.protectedHomes) && !boundaryContainedByAny(tree, spec.protectedHomes) {
			appendUniquePaths(&policy.ReadExec, tree)
		}
	}
	appendUniquePaths(&policy.ReadExec, spec.installFiles...)

	tempForbidden := append(slices.Clone(writeForbidden), spec.readOnlyRoots...)
	tempForbidden = append(tempForbidden, spec.worktreeMarkers...)
	tempGranted := false
	for _, tmp := range expandBoundaryPaths([]string{"/tmp", "/var/tmp", os.TempDir()}) {
		if !boundaryContainsAny(tmp, tempForbidden) && !boundaryContainedByAny(tmp, writeForbidden) {
			appendUniquePaths(&policy.ReadWrite, tmp)
			tempGranted = true
		}
	}
	if !tempGranted && policyDir != "" {
		runTmp := filepath.Join(policyDir, "tmp")
		if err := os.MkdirAll(runTmp, 0700); err == nil {
			appendUniquePaths(&policy.ReadWrite, expandBoundaryPath(runTmp)...)
			baseEnv := cmd.Env
			if baseEnv == nil {
				baseEnv = os.Environ()
			}
			cmd.Env = setEnvValue(baseEnv, "TMPDIR", runTmp)
		}
	}

	for _, ro := range spec.readOnlyRoots {
		if len(spec.dataDirPaths) > 0 && boundaryContainsAny(ro, spec.dataDirPaths) {
			appendUniquePaths(&policy.ReadOnly, expandLandlockExcluding(ro, spec.dataDirPaths)...)
		} else {
			appendUniquePaths(&policy.ReadOnly, ro)
		}
	}

	allWritable := append(slices.Clone(spec.projectWorkPaths), spec.writableRoots...)
	for _, rw := range allWritable {
		if boundaryContainedByAny(rw, spec.protectedHomes) && !spec.grantedInsideData(rw) {
			continue
		}
		if boundaryContainsAny(rw, writeForbidden) {
			appendUniquePaths(&policy.ReadWrite, expandLandlockExcluding(rw, writeForbidden)...)
		} else {
			appendUniquePaths(&policy.ReadWrite, rw)
		}
	}

	for _, path := range spec.worktreeMarkers {
		var stat unix.Stat_t
		if !slices.Contains(policy.ReadWrite, filepath.Dir(path)) || unix.Lstat(path, &stat) != nil ||
			stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Nlink != 1 {
			return boundaryResult{}, domain.Invalid
		}
		policy.Markers = append(policy.Markers, linuxWorktreeMarker{Path: path, Device: uint64(stat.Dev), Inode: stat.Ino})
	}
	if spec.directoryLock != "" {
		policy.LockParent = filepath.Dir(spec.directoryLock)
		if boundaryContainedByAny(policy.LockParent, policy.ReadWrite) {
			return boundaryResult{}, domain.Problem{Code: domain.Unavailable, Message: "无法保护执行凭据，登录锁与可写目录重叠"}
		}
	}
	encoded, err := json.Marshal(policy)
	if err != nil {
		return boundaryResult{}, err
	}
	var origArgs []string
	if len(cmd.Args) > 1 {
		origArgs = append([]string(nil), cmd.Args[1:]...)
	}
	result := boundaryResult{Enforcement: domain.BoundaryEnforced}
	needsMounts := policy.LockParent != "" || len(policy.Markers) != 0
	if !needsMounts {
		cmd.Path = "/proc/self/exe"
		cmd.Args = append([]string{cmd.Path, boundaryRunner, string(encoded), spec.origPath}, origArgs...)
	}
	launcher, err := os.Executable()
	if err != nil {
		if !needsMounts {
			return result, nil
		}
		return boundaryResult{}, err
	}
	const sandbox = "/usr/bin/bwrap"
	if _, err := os.Stat(sandbox); err != nil {
		if !needsMounts {
			return result, nil
		}
		return boundaryResult{Enforcement: domain.BoundaryUnavailable, Reason: "受限执行需要 bubblewrap 建立只读文件视图"}, nil
	}
	args := []string{sandbox, "--die-with-parent", "--ro-bind", "/", "/", "--dev", "/dev"}
	for _, path := range policy.ReadWrite {
		args = append(args, "--bind", path, path)
	}
	if policy.LockParent != "" {
		view := strings.TrimSuffix(spec.directoryLock, ".lock")
		if !filepath.IsAbs(spec.lockSource) || !filepath.IsAbs(view) || view == spec.directoryLock || view == spec.lockSource {
			return boundaryResult{}, domain.Invalid
		}
		args = append(args, "--bind", policy.LockParent, policy.LockParent, "--ro-bind", spec.lockSource, view)
	}
	for _, marker := range policy.Markers {
		args = append(args, "--ro-bind", marker.Path, marker.Path)
	}
	worker := append([]string{"--chdir", cmd.Dir, "--", launcher, boundaryRunner, string(encoded), spec.origPath}, origArgs...)
	if needsMounts {
		cmd.Path = sandbox
		cmd.Args = append(slices.Clone(args), worker...)
		result.gate = boundaryWorkerGate(len(args)+5, policy)
	}
	result.session = func(cmd *exec.Cmd) (*exec.Cmd, *workerGate) {
		flags := append(slices.Clone(args), "--unshare-user", "--disable-userns", "--unshare-pid", "--proc", "/proc")
		group := exec.Command(sandbox, append(flags[1:], worker...)...)
		group.Dir, group.Env = cmd.Dir, cmd.Env
		policy.Session = true
		gate := boundaryWorkerGate(len(flags)+5, policy)
		gate.group = openSessionGroup
		return group, gate
	}
	return result, nil
}

func applyLinuxBoundary(policy linuxBoundaryPolicy) error {
	if len(policy.Markers) > 0 && policy.GateFD < 3 {
		return domain.Invalid
	}
	for _, marker := range policy.Markers {
		var stat unix.Stat_t
		var mount unix.Statfs_t
		if unix.Lstat(marker.Path, &stat) != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Nlink != 1 ||
			uint64(stat.Dev) != marker.Device || stat.Ino != marker.Inode ||
			unix.Statfs(marker.Path, &mount) != nil || mount.Flags&unix.ST_RDONLY == 0 {
			return domain.Invalid
		}
	}
	abi, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if errno != 0 {
		return errno
	}
	const (
		fsRead      = unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR
		fsExec      = unix.LANDLOCK_ACCESS_FS_EXECUTE
		fsBaseWrite = unix.LANDLOCK_ACCESS_FS_WRITE_FILE |
			unix.LANDLOCK_ACCESS_FS_REMOVE_DIR | unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
			unix.LANDLOCK_ACCESS_FS_MAKE_CHAR | unix.LANDLOCK_ACCESS_FS_MAKE_DIR |
			unix.LANDLOCK_ACCESS_FS_MAKE_REG | unix.LANDLOCK_ACCESS_FS_MAKE_SOCK |
			unix.LANDLOCK_ACCESS_FS_MAKE_FIFO | unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK |
			unix.LANDLOCK_ACCESS_FS_MAKE_SYM
	)
	fsWrite := uint64(fsBaseWrite)
	if abi < 3 {
		return unix.ENOTSUP
	}
	fsWrite |= unix.LANDLOCK_ACCESS_FS_REFER | unix.LANDLOCK_ACCESS_FS_TRUNCATE
	handledFS := uint64(fsRead|fsExec) | fsWrite
	attrs := unix.LandlockRulesetAttr{
		Handled_access_fs: handledFS,
	}
	size := unsafe.Offsetof(attrs.Handled_access_net)
	ruleset, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attrs)), size, 0)
	if errno != 0 {
		return errno
	}
	defer unix.Close(int(ruleset))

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
		if err := addLandlockPath(ruleset, root, fsRead|fsExec|fsWrite, handledFS, true); err != nil {
			return err
		}
	}
	if policy.LockParent != "" {
		if err := addLandlockPath(ruleset, policy.LockParent, unix.LANDLOCK_ACCESS_FS_MAKE_DIR|unix.LANDLOCK_ACCESS_FS_REMOVE_DIR, handledFS, false); err != nil {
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
