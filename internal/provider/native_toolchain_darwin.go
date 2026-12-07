package provider

import (
	"context"
	"debug/macho"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"agentworkspace/internal/proc"
	"agentworkspace/internal/workspacefs"

	"golang.org/x/sys/unix"
)

const darwinSystemPath = "/usr/bin:/bin:/usr/sbin:/sbin"

type darwinWorkerTool struct {
	name, executable string
	trees            []string
	files            []string
}

func installDarwinWorkerTools(ctx context.Context, worker, goRoot string, profile *darwinNativeProfile) (string, error) {
	protected, err := workspacefs.NativeHostCredentialPaths()
	if err != nil {
		return "", err
	}
	bin := filepath.Join(worker, "tool-bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		return "", err
	}
	paths := filepath.SplitList(proc.UserPath())
	developerRoot := darwinToolTree(darwinDeveloperCommand(ctx, worker, "/usr/bin/xcode-select", "-p"))
	tools := []darwinWorkerTool{
		darwinGitTool(ctx, paths, worker, developerRoot),
		darwinGoTool(paths, goRoot),
		darwinPythonTool(paths),
		{name: "rg", executable: darwinToolPath(proc.ToolIn("rg", paths))},
	}
	tools = append(tools, darwinNodeTools(paths)...)
	tools = append(tools, darwinRustTools(ctx, paths, worker, protected)...)
	for _, tool := range tools {
		if tool.executable == "" || !darwinToolReadable(tool.executable, protected) {
			continue
		}
		baseFiles := append([]string{tool.executable}, tool.files...)
		tool.files = append(tool.files, tool.executable)
		for _, bin := range baseFiles {
			tool.files = append(tool.files, darwinToolLibraries(ctx, bin, protected)...)
		}
		if slices.ContainsFunc(tool.files, func(path string) bool { return !darwinToolReadable(path, protected) }) ||
			slices.ContainsFunc(tool.trees, func(path string) bool { return !darwinToolReadable(path, protected) }) {
			continue
		}
		if err := os.Symlink(tool.executable, filepath.Join(bin, tool.name)); err != nil {
			return "", err
		}
		profile.readTrees = append(profile.readTrees, tool.trees...)
		profile.readFiles = append(profile.readFiles, tool.files...)
		profile.denyWrites = append(profile.denyWrites, tool.trees...)
		profile.denyWrites = append(profile.denyWrites, tool.files...)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	for _, tree := range darwinDeveloperTools(developerRoot) {
		if darwinToolReadable(tree, protected) {
			profile.readTrees = append(profile.readTrees, tree)
			profile.denyWrites = append(profile.denyWrites, tree)
		}
	}
	profile.denyWrites = append(profile.denyWrites, bin)
	return bin + ":" + darwinSystemPath, nil
}

func darwinToolReadable(path string, protected []string) bool {
	home, _ := os.UserHomeDir()
	cargoHome := os.Getenv("CARGO_HOME")
	if cargoHome == "" && home != "" {
		cargoHome = filepath.Join(home, ".cargo")
	}
	if cargoHome != "" && darwinPathsOverlap(path, cargoHome) {
		return false
	}
	config := filepath.Join(home, ".config")
	for _, target := range protected {
		if target == config && strings.HasPrefix(path, config+string(filepath.Separator)) {
			rel, err := filepath.Rel(config, path)
			parts := strings.Split(rel, string(filepath.Separator))
			if err == nil && len(parts) >= 6 && parts[0] == "nvm" && parts[1] == "versions" && parts[2] == "node" {
				continue
			}
		}
		if darwinPathsOverlap(path, target) {
			return false
		}
	}
	return true
}

func darwinToolPath(path string) string {
	if !filepath.IsAbs(path) {
		return ""
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return ""
	}
	info, err := os.Lstat(resolved)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return ""
	}
	return resolved
}

func darwinToolTree(path string) string {
	if !filepath.IsAbs(path) {
		return ""
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return ""
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return ""
	}
	return resolved
}

func darwinDeveloperCommand(ctx context.Context, scratch, executable string, args ...string) string {
	lookup, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(lookup, executable, args...)
	cmd.WaitDelay = 500 * time.Millisecond
	cmd.Dir = scratch
	cmd.Env = []string{"PATH=" + darwinSystemPath, "LC_ALL=C", "HOME=" + scratch}
	if selected := os.Getenv("DEVELOPER_DIR"); filepath.IsAbs(selected) {
		cmd.Env = append(cmd.Env, "DEVELOPER_DIR="+selected)
	}
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	path := strings.TrimSpace(string(out))
	if !filepath.IsAbs(path) {
		return ""
	}
	return path
}

func darwinDeveloperTools(prefix string) []string {
	if prefix == "" || darwinToolPath(filepath.Join(prefix, "usr", "bin", "git")) == "" {
		return nil
	}
	var trees []string
	for _, folder := range []string{"usr", "SDKs", "Toolchains", "Platforms"} {
		if tree := darwinToolTree(filepath.Join(prefix, folder)); strings.HasPrefix(tree, prefix+string(filepath.Separator)) {
			trees = append(trees, tree)
		}
	}
	return trees
}

func darwinGitTool(ctx context.Context, paths []string, scratch, developerRoot string) darwinWorkerTool {
	tool := darwinWorkerTool{name: "git", executable: darwinToolPath(proc.ToolIn("git", paths))}
	if tool.executable == "/usr/bin/git" {
		tool.executable = darwinToolPath(filepath.Join(developerRoot, "usr", "bin", "git"))
		if tool.executable == "" {
			tool.executable = darwinToolPath(darwinDeveloperCommand(ctx, scratch, "/usr/bin/xcrun", "--find", "git"))
		}
	}
	if tool.executable == "" {
		return tool
	}
	prefix := filepath.Dir(filepath.Dir(tool.executable))
	if helpers := darwinToolTree(filepath.Join(prefix, "libexec", "git-core")); helpers != "" {
		tool.trees = append(tool.trees, helpers)
	}
	return tool
}

func darwinGoTool(paths []string, override string) darwinWorkerTool {
	tool := darwinWorkerTool{name: "go"}
	candidate := proc.ToolIn("go", paths)
	switch {
	case override != "":
		candidate = filepath.Join(override, "bin", "go")
	case candidate == "":
		candidate = filepath.Join(runtime.GOROOT(), "bin", "go")
	}
	tool.executable = darwinToolPath(candidate)
	if tool.executable == "" {
		return tool
	}
	root := filepath.Dir(filepath.Dir(tool.executable))
	if darwinToolTree(filepath.Join(root, "pkg", "tool")) != "" &&
		darwinToolTree(filepath.Join(root, "src")) != "" {
		for _, name := range []string{"pkg", "src", "lib"} {
			if tree := darwinToolTree(filepath.Join(root, name)); tree != "" && strings.HasPrefix(tree, root+string(filepath.Separator)) {
				tool.trees = append(tool.trees, tree)
			}
		}
		for _, name := range []string{"VERSION", "go.env"} {
			if info, err := os.Lstat(filepath.Join(root, name)); err == nil && info.Mode().IsRegular() {
				tool.files = append(tool.files, filepath.Join(root, name))
			}
		}
	} else {
		tool.executable = ""
	}
	return tool
}

func darwinNodeTools(paths []string) []darwinWorkerTool {
	node := darwinToolPath(proc.ToolIn("node", paths))
	if node == "" {
		return nil
	}
	tools := []darwinWorkerTool{{name: "node", executable: node}}
	prefix := filepath.Dir(filepath.Dir(node))
	npm := darwinToolPath(filepath.Join(prefix, "bin", "npm"))
	npmRoot := darwinToolTree(filepath.Join(prefix, "lib", "node_modules", "npm"))
	if npmRoot != "" && strings.HasPrefix(npm, npmRoot+string(filepath.Separator)) {
		tools = append(tools, darwinWorkerTool{name: "npm", executable: npm, trees: []string{npmRoot}})
	}
	if pnpm := darwinToolPath(proc.ToolIn("pnpm", paths)); pnpm != "" {
		tool := darwinWorkerTool{name: "pnpm", executable: pnpm}
		if pkg := darwinNodePackageTree(pnpm); pkg != "" {
			tool.trees = []string{pkg}
		} else if filepath.Base(filepath.Dir(pnpm)) == "bin" {
			prefix := filepath.Dir(filepath.Dir(pnpm))
			if tree := darwinToolTree(filepath.Join(prefix, "lib", "node_modules", "pnpm")); tree != "" {
				tool.trees = []string{tree}
			}
		}
		tools = append(tools, tool)
	}
	return tools
}

func darwinNodePackageTree(executable string) string {
	marker := string(filepath.Separator) + "node_modules" + string(filepath.Separator)
	idx := strings.LastIndex(executable, marker)
	if idx < 0 {
		return ""
	}
	after := executable[idx+len(marker):]
	name, _, ok := strings.Cut(after, string(filepath.Separator))
	if !ok || name == "" {
		return ""
	}
	if strings.HasPrefix(name, "@") {
		scope, rest, scoped := strings.Cut(after, string(filepath.Separator))
		pkg, _, hasPkg := strings.Cut(rest, string(filepath.Separator))
		if !scoped || !hasPkg || pkg == "" {
			return ""
		}
		name = filepath.Join(scope, pkg)
	}
	return darwinToolTree(filepath.Join(executable[:idx], "node_modules", name))
}

func darwinRustTools(ctx context.Context, paths []string, scratch string, protected []string) []darwinWorkerTool {
	rustc := darwinToolPath(proc.ToolIn("rustc", paths))
	if rustc == "" {
		return nil
	}
	sysroot := darwinRustSysroot(ctx, scratch, rustc)
	sysroot = darwinToolTree(sysroot)
	if sysroot == "" || !darwinToolReadable(sysroot, protected) {
		return nil
	}
	var tools []darwinWorkerTool
	for _, name := range []string{"rustc", "cargo"} {
		bin := darwinToolPath(filepath.Join(sysroot, "bin", name))
		if bin == "" || !strings.HasPrefix(bin, sysroot+string(filepath.Separator)) {
			continue
		}
		tools = append(tools, darwinWorkerTool{name: name, executable: bin, trees: []string{sysroot}})
	}
	return tools
}

func darwinRustSysroot(ctx context.Context, scratch, rustc string) string {
	lookup, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(lookup, rustc, "--print", "sysroot")
	cmd.WaitDelay = 500 * time.Millisecond
	cmd.Dir = scratch
	env := []string{"PATH=" + proc.UserPath(), "LC_ALL=C"}
	if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) {
		env = append(env, "HOME="+home)
	} else {
		env = append(env, "HOME="+scratch)
	}
	for _, key := range []string{"RUSTUP_HOME", "RUSTUP_TOOLCHAIN"} {
		if val := os.Getenv(key); val != "" {
			env = append(env, key+"="+val)
		}
	}
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	path := strings.TrimSpace(string(out))
	if !filepath.IsAbs(path) {
		return ""
	}
	return path
}

func darwinPythonTool(paths []string) darwinWorkerTool {
	tool := darwinWorkerTool{name: "python3", executable: darwinToolPath(proc.ToolIn("python3", paths))}
	if tool.executable == "" {
		return tool
	}
	root := filepath.Dir(filepath.Dir(tool.executable))
	if filepath.Base(filepath.Dir(root)) == "Versions" &&
		filepath.Base(filepath.Dir(filepath.Dir(root))) == "Python.framework" {
		if lib := darwinToolTree(filepath.Join(root, "lib")); lib != "" {
			tool.trees = append(tool.trees, lib)
		}
		if app := darwinToolTree(filepath.Join(root, "Resources", "Python.app")); app != "" {
			tool.trees = append(tool.trees, app)
			if appExec := darwinToolPath(filepath.Join(app, "Contents", "MacOS", "Python")); appExec != "" {
				tool.files = append(tool.files, appExec)
			}
		}
	}
	return tool
}

func darwinToolLibraries(ctx context.Context, executable string, protected []string) []string {
	var files []string
	pending := []string{executable}
	seen := map[string]bool{executable: true}
	for len(pending) != 0 && ctx.Err() == nil {
		path := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		for _, library := range darwinImportedLibraries(path) {
			if !filepath.IsAbs(library) || strings.HasPrefix(library, "/usr/lib/") || strings.HasPrefix(library, "/System/") {
				continue
			}
			real, err := filepath.EvalSymlinks(library)
			if err != nil || !darwinToolReadable(real, protected) || !darwinToolReadable(library, protected) {
				continue
			}
			if filepath.Ext(real) != ".dylib" && !strings.Contains(real, ".framework/Versions/") {
				continue
			}
			info, err := os.Lstat(real)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			files = append(files, library, real)
			if !seen[real] {
				seen[real] = true
				pending = append(pending, real)
			}
		}
	}
	return files
}

func darwinImportedLibraries(path string) []string {
	raw, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil
	}
	defer raw.Close()
	info, err := raw.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	file, err := macho.NewFile(raw)
	if err == nil {
		libs, _ := file.ImportedLibraries()
		return libs
	}
	fat, err := macho.NewFatFile(raw)
	if err != nil {
		return nil
	}
	var libraries []string
	for _, arch := range fat.Arches {
		libs, _ := arch.ImportedLibraries()
		libraries = append(libraries, libs...)
	}
	return libraries
}
