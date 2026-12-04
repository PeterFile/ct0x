package proc

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

func UserPath() string      { return host.userPath() }
func UserBinDirs() []string { return host.userBinDirs() }
func LoginPath() []string   { return host.loginPath() }

func SystemDirs(paths ...string) []string {
	if len(paths) == 0 {
		paths = host.system
	}
	return absoluteDirs(paths)
}

func (f *finder) inheritedPath() []string {
	return absoluteDirs(filepath.SplitList(f.getenv("PATH")))
}

func (f *finder) loginPath() []string {
	return absoluteDirs(slices.Concat(f.inheritedPath(), f.system))
}

func (f *finder) userPath() string {
	dirs := absoluteDirs(slices.Concat(f.inheritedPath(), f.userBinDirs(), f.system))
	return strings.Join(dirs, string(os.PathListSeparator))
}

func systemDirsFor(goos string) []string {
	dirs := []string{"/usr/local/bin", "/usr/local/sbin", "/usr/bin", "/bin", "/usr/sbin", "/sbin"}
	switch goos {
	case "darwin":
		return slices.Concat(pathConfig("/etc/paths", "/etc/paths.d"), []string{"/opt/homebrew/bin", "/opt/local/bin"}, dirs)
	case "linux":
		return slices.Concat([]string{"/home/linuxbrew/.linuxbrew/bin"}, dirs,
			[]string{"/snap/bin", "/run/current-system/sw/bin", "/nix/var/nix/profiles/default/bin"})
	default:
		return nil
	}
}

func pathConfig(path, dir string) []string {
	paths := strings.Split(string(readSmall(path, 64<<10)), "\n")
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		for line := range strings.SplitSeq(string(readSmall(filepath.Join(dir, entry.Name()), 64<<10)), "\n") {
			paths = append(paths, line)
		}
	}
	for i := range paths {
		paths[i] = strings.TrimSpace(paths[i])
	}
	return absoluteDirs(paths)
}

func (f *finder) homebrewBins(tool string) []string {
	cellars := []string{f.envPath("HOMEBREW_CELLAR", ""), subdir(f.envPath("HOMEBREW_PREFIX", ""), "Cellar")}
	for _, dir := range f.loginPath() {
		if filepath.Base(dir) == "bin" {
			cellars = append(cellars, filepath.Join(filepath.Dir(dir), "Cellar"))
		}
	}
	var bins []string
	for _, cellar := range absoluteDirs(cellars) {
		bins = append(bins, versionBins(filepath.Join(cellar, tool), "bin", "")...)
	}
	return bins
}

func (f *finder) standaloneRoot(dir string) string {
	home := f.envPath("HOME", "")
	if home == "" {
		return ""
	}
	home, err := filepath.EvalSymlinks(home)
	if err != nil {
		return ""
	}
	root := filepath.Join(home, dir)
	if real, err := filepath.EvalSymlinks(root); err != nil || real != root {
		return ""
	}
	return root
}

func (f *finder) piStandalonePaths() []string {
	root := f.standaloneRoot(piStandaloneDir)
	if root == "" {
		return nil
	}
	entries, _ := os.ReadDir(root)
	var paths []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		path := filepath.Join(root, entry.Name(), "pi")
		if version, _ := piStandaloneVersion(path); version != "" && executable(path) != nil {
			paths = append(paths, path)
		}
	}
	return paths
}

func (f *finder) claudeStandalonePaths() []string {
	root := f.standaloneRoot(".local/share/claude/versions")
	if root == "" {
		return nil
	}
	entries, _ := os.ReadDir(root)
	var paths []string
	for _, entry := range entries {
		version := normalizedVersion(entry.Name())
		if !entry.Type().IsRegular() || version == "" {
			continue
		}
		path := filepath.Join(root, entry.Name())
		if id, ok := inspectTool("claude", path, false); ok && id.real == path && id.version == version {
			paths = append(paths, path)
		}
	}
	return paths
}

func absoluteDirs(paths []string) []string {
	var result []string
	seen := make(map[string]bool, len(paths))
	for _, path := range paths {
		if !filepath.IsAbs(path) {
			continue
		}
		path = filepath.Clean(path)
		if !seen[path] {
			seen[path] = true
			result = append(result, path)
		}
	}
	return result
}

func (f *finder) envPath(key, fallback string) string {
	if path := f.getenv(key); filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return fallback
}

func subdir(root string, parts ...string) string {
	if root == "" {
		return ""
	}
	return filepath.Join(append([]string{root}, parts...)...)
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func (f *finder) userBinDirs() []string {
	home := f.envPath("HOME", "")
	data := f.envPath("XDG_DATA_HOME", subdir(home, ".local", "share"))
	dirs := []string{
		subdir(f.envPath("BUN_INSTALL", subdir(home, ".bun")), "bin"),
		subdir(home, ".local", "bin"),
		subdir(home, ".opencode", "bin"),
		subdir(home, ".npm-global", "bin"),
		subdir(home, ".npm", "bin"),
		subdir(f.envPath("npm_config_prefix", f.envPath("NPM_CONFIG_PREFIX", "")), "bin"),
		subdir(f.envPath("VOLTA_HOME", subdir(home, ".volta")), "bin"),
		subdir(f.envPath("ASDF_DATA_DIR", subdir(home, ".asdf")), "shims"),
		subdir(f.envPath("CARGO_HOME", subdir(home, ".cargo")), "bin"),
		subdir(f.envPath("DENO_INSTALL", subdir(home, ".deno")), "bin"),
		f.envPath("PNPM_HOME", subdir(data, "pnpm")),
		subdir(home, ".nix-profile", "bin"),
	}
	if f.goos == "darwin" {
		dirs = append(dirs, subdir(home, "Library", "pnpm"))
	}
	if nvm := f.envPath("NVM_DIR", subdir(home, ".nvm")); nvm != "" {
		dirs = append(dirs, nvmBins(nvm)...)
	}
	for _, manager := range f.managerDirs() {
		dirs = append(dirs, manager.shims)
		dirs = append(dirs, versionBins(subdir(manager.installs, "node"), "bin", "")...)
	}
	fnm := []string{f.envPath("FNM_DIR", ""), subdir(data, "fnm"), subdir(home, ".fnm")}
	if f.goos == "darwin" {
		fnm = append(fnm, subdir(home, "Library", "Application Support", "fnm"))
	}
	for _, root := range absoluteDirs(fnm) {
		dirs = append(dirs, subdir(root, "aliases", "default", "bin"))
		dirs = append(dirs, versionBins(subdir(root, "node-versions"), filepath.Join("installation", "bin"), "")...)
	}
	return slices.DeleteFunc(absoluteDirs(dirs), func(path string) bool { return !isDir(path) })
}

type installedVersion struct {
	name    string
	numbers []int
}

func versionNumbers(s string) []int {
	parts := strings.Split(strings.TrimPrefix(s, "v"), ".")
	if len(parts) > 3 {
		return nil
	}
	numbers := make([]int, 0, len(parts))
	for _, part := range parts {
		n, err := strconv.ParseUint(part, 10, 31)
		if err != nil {
			return nil
		}
		numbers = append(numbers, int(n))
	}
	return numbers
}

func installedVersions(root, bin string) []installedVersion {
	if root == "" {
		return nil
	}
	entries, _ := os.ReadDir(root)
	var versions []installedVersion
	for _, entry := range entries {
		if name := entry.Name(); isDir(filepath.Join(root, name, bin)) {
			versions = append(versions, installedVersion{name, versionNumbers(name)})
		}
	}
	slices.SortStableFunc(versions, func(a, b installedVersion) int {
		return slices.Compare(b.numbers, a.numbers)
	})
	return versions
}

func versionBins(root, bin, selector string) []string {
	var dirs []string
	prefix := versionNumbers(selector)
	for _, version := range installedVersions(root, bin) {
		if selector == "" || selector == version.name || len(prefix) > 0 &&
			len(version.numbers) >= len(prefix) && slices.Equal(prefix, version.numbers[:len(prefix)]) {
			dirs = append(dirs, filepath.Join(root, version.name, bin))
		}
	}
	return dirs
}

var nvmAliasName = regexp.MustCompile(`^(?:[a-zA-Z0-9][a-zA-Z0-9_.-]*|lts/(?:[a-zA-Z0-9][a-zA-Z0-9-]*|\*))$`)

func nvmBins(nvm string) []string {
	root := filepath.Join(nvm, "versions", "node")
	bins := versionBins(root, "bin", "")
	alias := "default"
	for range 16 {
		if !nvmAliasName.MatchString(alias) {
			break
		}
		next := strings.TrimSpace(string(readSmall(filepath.Join(nvm, "alias", alias), 256)))
		if next == "" {
			if alias == "stable" || alias == "node" {
				return bins
			}
			if matches := versionBins(root, "bin", alias); len(matches) > 0 {
				bins = slices.DeleteFunc(bins, func(path string) bool { return path == matches[0] })
				return append(matches[:1:1], bins...)
			}
			break
		}
		alias = next
	}
	return bins
}
