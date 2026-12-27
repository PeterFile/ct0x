package localsandbox

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	bwrapPath      = "/usr/bin/bwrap"
	helperPath     = "/.agent-workspace/jail"
	tmpPath        = "/.agent-workspace/tmp"
	worktreeGitBin = "/.agent-workspace/git-bin"
	helperArg      = "agent-workspace-linux-jail"
	pendingFD      = "unattached"
)

type bindRoot struct {
	Path   string
	Device uint64
	Inode  uint64
	Write  bool
}

type readOnlyBindMount struct {
	bindRoot
	Target string
}

type launchPlan struct {
	Roots                []bindRoot
	ReadFiles            []string
	ReadOnlyFiles        []bindRoot
	ReadOnlyBinds        []readOnlyBindMount
	Executable           bindRoot
	AuxiliaryExecutables []bindRoot
	IsolateCompanion     bool
	RestrictExecutables  bool
	WorkingDirectory     bindRoot
	Relay                *loopbackPlan
	Scratch              string
	Terminal             *TerminalSize
	PolicyTerminal       bool
	WorktreeGit          *worktreeGitMounts
}

type worktreeGitMounts struct {
	Directory bindRoot
	Marker    bindRoot
}

var systemRoots = []string{"/usr/bin", "/usr/sbin", "/usr/lib", "/usr/lib64", "/usr/include", "/usr/share", "/usr/libexec", "/bin", "/sbin", "/lib", "/lib64"}
var systemFiles = []string{"/etc/ld.so.cache", "/etc/localtime", "/etc/nsswitch.conf", "/etc/passwd", "/etc/group"}

func command(path string, args []string, spec Spec, relay *PrivateLoopback) (*exec.Cmd, error) {
	cwd, err := canonicalRoot(spec.WorkingDir)
	if err != nil {
		return nil, err
	}
	private, err := canonicalRoot(spec.PrivateDir)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, fmt.Errorf("工作程序路径必须是规范绝对路径")
	}
	executable, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	entry, err := identify(executable, false)
	if err != nil {
		return nil, err
	}

	protectedInput := spec.ProtectedPaths
	if spec.WorktreeGit != nil {
		common, err := canonicalRoot(spec.WorktreeGit.CommonDir)
		if err != nil {
			return nil, err
		}
		protectedInput = append(slices.Clone(protectedInput), common)
	}
	protected, err := protectedPaths(protectedInput)
	if err != nil {
		return nil, err
	}
	if err := exclude(executable, protected); err != nil {
		return nil, err
	}
	if err := exclude(private, protected); err != nil {
		return nil, err
	}
	var privateStat unix.Stat_t
	if err := unix.Stat(private, &privateStat); err != nil {
		return nil, err
	}
	if privateStat.Uid != uint32(os.Geteuid()) || privateStat.Mode&0077 != 0 {
		return nil, fmt.Errorf("工作器私有目录必须由当前用户独占")
	}
	mounts, aliases, err := systemMounts(protected)
	if err != nil {
		return nil, err
	}
	working, err := identify(cwd, true)
	if err != nil {
		return nil, err
	}
	plan := launchPlan{Executable: entry, WorkingDirectory: working, Scratch: tmpPath, Terminal: spec.Terminal,
		IsolateCompanion: spec.IsolateCompanion, PolicyTerminal: spec.PolicyTerminal, RestrictExecutables: spec.RestrictExecutables}
	if spec.RestrictExecutables {
		for path := range mounts {
			switch path {
			case "/lib", "/lib64", "/usr/lib", "/usr/lib64":
			default:
				delete(mounts, path)
			}
		}
	}
	for system := range mounts {
		if overlaps(system, private) {
			return nil, fmt.Errorf("工作器私有目录与系统工具链重叠")
		}
	}
	if err := addDirectory(mounts, private, true); err != nil {
		return nil, err
	}
	workdirGranted := false
	for _, roots := range []struct {
		paths     []string
		write     bool
		workspace bool
	}{
		{spec.ReadOnlyRoots, false, true}, {spec.WritableRoots, true, true}, {spec.ToolchainRoots, false, false},
	} {
		for _, path := range roots.paths {
			root, err := canonicalRoot(path)
			if err != nil {
				return nil, err
			}
			if err := exclude(root, protected); err != nil {
				return nil, err
			}
			if overlaps(root, private) {
				return nil, fmt.Errorf("授权目录与工作器私有目录重叠")
			}
			if roots.workspace && within(root, cwd) {
				workdirGranted = true
			}
			if roots.write {
				for _, system := range systemRoots {
					if overlaps(system, root) {
						return nil, fmt.Errorf("写入目录与系统工具链重叠")
					}
				}
			}
			if err := addDirectory(mounts, root, roots.write); err != nil {
				return nil, err
			}
			if want, ok := spec.ExpectedRootKeys[path]; ok {
				actual := mounts[root]
				if got := fmt.Sprintf("workspace:%d:%d", actual.Device, actual.Inode); want != got {
					return nil, fmt.Errorf("授权目录已换位: %s", path)
				}
			}
		}
	}
	if !workdirGranted {
		return nil, fmt.Errorf("工作目录不在授权范围内")
	}
	if relay != nil && relay.Tunnel {
		const sslCertsDir = "/etc/ssl/certs"
		if resolvedCerts, certErr := filepath.EvalSymlinks(sslCertsDir); certErr == nil {
			if err := exclude(resolvedCerts, protected); err != nil {
				return nil, err
			}
			if err := addDirectory(mounts, resolvedCerts, false); err != nil {
				return nil, err
			}
			if resolvedCerts != sslCertsDir {
				aliases = append(aliases, alias{sslCertsDir, resolvedCerts})
			}
		} else if !os.IsNotExist(certErr) {
			return nil, certErr
		}
	}
	for _, root := range mounts {
		if root.Write && within(root.Path, executable) {
			return nil, fmt.Errorf("工作程序必须置于只读工具范围")
		}
		plan.Roots = append(plan.Roots, root)
	}
	slices.SortFunc(plan.Roots, func(a, b bindRoot) int { return strings.Compare(a.Path, b.Path) })
	plan.ReadOnlyFiles, err = kernelReadOnlyFiles(spec, protected)
	if err != nil {
		return nil, err
	}
	plan.ReadOnlyBinds, err = kernelReadOnlyBinds(spec, private, protected)
	if err != nil {
		return nil, err
	}
	if spec.WorktreeGit != nil {
		plan.WorktreeGit, err = kernelWorktreeGit(*spec.WorktreeGit, cwd, private, spec.WritableRoots, plan.Roots, protected)
		if err != nil {
			return nil, err
		}
	}
	auxiliary := spec.AuxiliaryExecutables
	if spec.RestrictExecutables {
		auxiliary = slices.Clone(auxiliary)
		for i, name := range auxiliary {
			dir := filepath.Dir(name)
			if dir != "/usr/bin" && dir != "/bin" {
				continue
			}
			path, err := filepath.EvalSymlinks(name)
			if err != nil {
				return nil, err
			}
			auxiliary[i] = path
			entry := filepath.Join("/usr/bin", filepath.Base(name))
			if path != entry {
				aliases = append(aliases, alias{path: entry, target: path})
			}
		}
	}
	if spec.WorktreeGit != nil {
		auxiliary = append(slices.Clone(auxiliary), spec.WorktreeGit.Git)
	}
	plan.AuxiliaryExecutables, err = kernelAuxiliaryExecutables(auxiliary, plan.Roots, protected)
	if err != nil {
		return nil, err
	}

	if _, err := os.Stat(bwrapPath); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	hostExe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	hostExe, err = filepath.EvalSymlinks(hostExe)
	if err != nil {
		return nil, err
	}
	for _, root := range plan.Roots {
		if root.Write && within(root.Path, hostExe) {
			return nil, fmt.Errorf("工作树不可包含工作台程序")
		}
	}
	argv := []string{"--unshare-user", "--unshare-ipc", "--unshare-pid", "--unshare-uts", "--unshare-net", "--disable-userns", "--die-with-parent", "--new-session", "--clearenv", "--dev", "/dev", "--proc", "/proc", "--tmpfs", tmpPath}
	for _, root := range plan.Roots {
		option := "--ro-bind"
		if root.Write {
			option = "--bind"
		}
		argv = append(argv, option, root.Path, root.Path)
	}
	for _, marker := range plan.ReadOnlyFiles {
		argv = append(argv, "--ro-bind", marker.Path, marker.Path)
	}
	for _, roBind := range plan.ReadOnlyBinds {
		argv = append(argv, "--ro-bind", roBind.Path, roBind.Target)
		plan.ReadFiles = append(plan.ReadFiles, roBind.Target)
	}
	if view := plan.WorktreeGit; view != nil {
		argv = append(argv, "--ro-bind", view.Directory.Path, view.Directory.Path,
			"--ro-bind", spec.WorktreeGit.Marker, view.Marker.Path,
			"--dir", worktreeGitBin, "--symlink", spec.WorktreeGit.Git, filepath.Join(worktreeGitBin, "git"))
	}
	for _, tool := range plan.AuxiliaryExecutables {
		argv = append(argv, "--ro-bind", tool.Path, tool.Path)
	}
	if relay != nil {
		plan.Relay, err = preparePrivateLoopback(*relay, private, protected)
		if err != nil {
			return nil, err
		}
		argv = append(argv, "--ro-bind", relay.Socket, loopbackSocketPath)
		if plan.Relay.CA != nil {
			argv = append(argv, "--ro-bind", plan.Relay.CA.Path, loopbackCAPath)
			plan.ReadFiles = append(plan.ReadFiles, loopbackCAPath)
		}
		for _, path := range []string{"/proc/kcore", "/proc/kmsg", "/proc/keys", "/proc/sysrq-trigger", "/proc/timer_list",
			"/proc/iomem", "/proc/ioports", "/proc/kallsyms", "/proc/sched_debug"} {
			if _, err := os.Lstat(path); err == nil {
				argv = append(argv, "--ro-bind", "/dev/null", path)
			} else if !os.IsNotExist(err) {
				return nil, err
			}
		}
		argv = append(argv, "--remount-ro", "/proc")
	}
	for _, pair := range aliases {
		argv = append(argv, "--symlink", pair.target, pair.path)
	}
	for _, file := range systemFiles {
		if spec.RestrictExecutables && file != "/etc/ld.so.cache" {
			continue
		}
		if err := exclude(file, protected); err != nil {
			return nil, err
		}
		if _, err := os.Stat(file); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return nil, err
		}
		argv = append(argv, "--ro-bind", file, file)
		plan.ReadFiles = append(plan.ReadFiles, file)
	}
	searchPath := append([]string{"/usr/bin", "/bin"}, toolBins(spec.ToolchainRoots)...)
	if spec.WorktreeGit != nil {
		searchPath = append([]string{worktreeGitBin}, searchPath...)
	}
	argv = append(argv, "--ro-bind", executable, executable, "--ro-bind", hostExe, helperPath,
		"--setenv", "PATH", strings.Join(searchPath, ":"), "--setenv", "HOME", private,
		"--setenv", "LC_ALL", "C", "--setenv", "TMPDIR", tmpPath,
		"--chdir", cwd, "--", helperPath, helperArg, pendingFD)
	data, err := json.Marshal(plan)
	if err != nil {
		return nil, err
	}
	argv = append(argv, string(data), executable)
	argv = append(argv, args...)
	cmd := exec.Command(bwrapPath, argv...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
	return cmd, nil
}

func kernelReadOnlyFiles(spec Spec, protected []string) ([]bindRoot, error) {
	files := slices.Clone(spec.ReadOnlyFiles)
	slices.Sort(files)
	mounts := make([]bindRoot, 0, len(files))
	for _, path := range slices.Compact(files) {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path {
			return nil, fmt.Errorf("只读文件必须是规范绝对路径")
		}
		if err := exclude(path, protected); err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(spec.WritableRoots, func(root string) bool { return root != path && within(root, path) }) {
			return nil, fmt.Errorf("只读文件必须属于已授权写入目录")
		}
		physical, err := filepath.EvalSymlinks(path)
		if err != nil || physical != path {
			return nil, fmt.Errorf("只读文件须使用实际绝对路径")
		}
		mount, err := identify(path, false)
		if err != nil {
			return nil, err
		}
		mounts = append(mounts, mount)
	}
	return mounts, nil
}

func kernelReadOnlyBinds(spec Spec, private string, protected []string) ([]readOnlyBindMount, error) {
	if len(spec.ReadOnlyBinds) == 0 && spec.WorktreeMarkerMask == "" {
		return nil, nil
	}
	mounts := make([]readOnlyBindMount, 0, len(spec.ReadOnlyBinds))
	seen := make(map[string]struct{}, len(spec.ReadOnlyBinds))
	if spec.WorktreeMarkerMask != "" {
		marker := filepath.Join(spec.WorkingDir, ".git")
		if spec.WorktreeGit != nil || !slices.Contains(spec.WritableRoots, spec.WorkingDir) || slices.Contains(spec.ReadOnlyFiles, marker) {
			return nil, fmt.Errorf("工作树指针的遮蔽范围无效")
		}
		if _, err := identify(marker, false); err != nil {
			return nil, err
		}
		path, err := canonicalRoot(spec.WorktreeMarkerMask)
		if err != nil || exclude(path, protected) != nil {
			return nil, fmt.Errorf("工作树指针的遮蔽文件无效")
		}
		mask, err := identify(path, false)
		if err != nil {
			return nil, err
		}
		mounts = append(mounts, readOnlyBindMount{bindRoot: mask, Target: marker})
	}
	for _, entry := range spec.ReadOnlyBinds {
		if !filepath.IsAbs(entry.Source) || filepath.Clean(entry.Source) != entry.Source ||
			!filepath.IsAbs(entry.Target) || filepath.Clean(entry.Target) != entry.Target ||
			!within(private, entry.Target) || entry.Target == private {
			return nil, fmt.Errorf("只读绑定路径无效")
		}
		if _, dup := seen[entry.Target]; dup {
			return nil, fmt.Errorf("重复的只读绑定目标: %s", entry.Target)
		}
		seen[entry.Target] = struct{}{}
		source, err := filepath.EvalSymlinks(entry.Source)
		if err != nil {
			return nil, err
		}
		if err := exclude(source, protected); err != nil {
			return nil, err
		}
		mount, err := identify(source, false)
		if err != nil {
			return nil, err
		}
		mounts = append(mounts, readOnlyBindMount{bindRoot: mount, Target: entry.Target})
	}
	return mounts, nil
}

func kernelAuxiliaryExecutables(paths []string, roots []bindRoot, protected []string) ([]bindRoot, error) {
	files := slices.Clone(paths)
	slices.Sort(files)
	var mounts []bindRoot
	for _, path := range slices.Compact(files) {
		if _, err := canonicalRoot(path); err != nil {
			return nil, fmt.Errorf("辅助程序必须使用实际绝对路径: %w", err)
		}
		if err := exclude(path, protected); err != nil {
			return nil, err
		}
		for _, root := range roots {
			if root.Write && overlaps(root.Path, path) {
				return nil, fmt.Errorf("辅助程序与可写挂载重叠: %s", path)
			}
		}
		mount, err := identify(path, false)
		if err != nil {
			return nil, err
		}
		mounts = append(mounts, mount)
	}
	return mounts, nil
}

type alias struct{ path, target string }

func systemMounts(protected []string) (map[string]bindRoot, []alias, error) {
	roots := make(map[string]bindRoot)
	var aliases []alias
	for _, path := range systemRoots {
		root, err := filepath.EvalSymlinks(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		if err := exclude(root, protected); err != nil {
			return nil, nil, err
		}
		if err := addDirectory(roots, root, false); err != nil {
			return nil, nil, err
		}
		if path != root {
			aliases = append(aliases, alias{path, root})
		}
	}
	return roots, aliases, nil
}

func protectedPaths(paths []string) ([]string, error) {
	result := make([]string, 0, len(paths)*2)
	for _, path := range paths {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path {
			return nil, fmt.Errorf("保护路径必须是规范绝对路径")
		}
		result = append(result, path)
		if real, err := filepath.EvalSymlinks(path); err == nil {
			result = append(result, real)
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}
	return result, nil
}

func canonicalRoot(path string) (string, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", fmt.Errorf("目录必须是规范绝对路径")
	}
	root, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	if root != path {
		return "", fmt.Errorf("授权目录必须使用实际路径: %s", root)
	}
	for _, reserved := range []string{"/.agent-workspace", "/proc", "/dev", "/sys", "/etc"} {
		if overlaps(reserved, root) {
			return "", fmt.Errorf("目录与沙箱入口或系统目录重叠")
		}
	}
	return root, nil
}

func addDirectory(roots map[string]bindRoot, path string, write bool) error {
	if existing, ok := roots[path]; ok {
		if existing.Write != write {
			return fmt.Errorf("同一目录同时标记为只读和可写: %s", path)
		}
		return nil
	}
	root, err := identify(path, true)
	if err != nil {
		return err
	}
	root.Write = write
	roots[root.Path] = root
	return nil
}

func identify(path string, directory bool) (bindRoot, error) {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return bindRoot{}, err
	}
	mode := uint32(unix.S_IFREG)
	if directory {
		mode = unix.S_IFDIR
	}
	if st.Mode&unix.S_IFMT != mode {
		return bindRoot{}, fmt.Errorf("路径类型与执行范围不符: %s", path)
	}
	return bindRoot{Path: path, Device: uint64(st.Dev), Inode: st.Ino}, nil
}

func exclude(path string, protected []string) error {
	for _, blocked := range protected {
		if overlaps(path, blocked) {
			return fmt.Errorf("内核沙箱无法挂载与保护路径重叠的目录或文件: %s", path)
		}
	}
	return nil
}

func overlaps(a, b string) bool { return within(a, b) || within(b, a) }

func within(root, path string) bool {
	return root == "/" || root == path || strings.HasPrefix(path, root+"/")
}

func toolBins(roots []string) []string {
	var bins []string
	for _, root := range roots {
		bins = append(bins, filepath.Join(root, "bin"))
	}
	return bins
}

func commandHelperIndex(cmd *exec.Cmd) (int, error) {
	if cmd == nil || cmd.Path != bwrapPath || cmd.Process != nil || len(cmd.ExtraFiles) != 0 {
		return 0, fmt.Errorf("工作器必须在启动及附加文件描述符之前绑定内核回执")
	}
	for i, arg := range cmd.Args {
		if arg == "--" && i+4 < len(cmd.Args) && cmd.Args[i+1] == helperPath && cmd.Args[i+2] == helperArg && cmd.Args[i+3] == pendingFD {
			return i + 3, nil
		}
	}
	return 0, fmt.Errorf("无法为该命令绑定内核回执")
}

func (r bindRoot) check(directory bool) error {
	actual, err := identify(r.Path, directory)
	if err != nil {
		return err
	}
	if r.Device != actual.Device || r.Inode != actual.Inode {
		return fmt.Errorf("挂载身份与授权不符: %s", r.Path)
	}
	return nil
}

func helperDescriptor() (int, error) {
	if len(os.Args) < 5 {
		return -1, fmt.Errorf("工作器缺少放行凭据")
	}
	fd, err := strconv.Atoi(os.Args[2])
	if err != nil || fd != 3 {
		return -1, fmt.Errorf("工作器缺少放行凭据")
	}
	return fd, nil
}
