package provider

import (
	"os"
	"path/filepath"

	"agentworkspace/internal/proc"
)

func canonicalPath(path string) string {
	if path == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return path
}

func isolatedInstallRoots(path string) (readTrees, readFiles []string) {
	if path != "" {
		addIsolatedExecutableRoot(path, &readTrees, &readFiles)
		names := []string{filepath.Base(canonicalPath(path))}
		for _, builtin := range []string{"codex", "pi"} {
			if builtin != names[0] {
				names = append(names, builtin)
			}
		}
		for _, name := range names {
			if name == "" {
				continue
			}
			if _, metaFiles := proc.ExecutableMetadata(name, path); len(metaFiles) != 0 {
				for _, target := range metaFiles {
					if target != path {
						addIsolatedExecutableRoot(target, &readTrees, &readFiles)
					}
				}
				break
			}
		}
	}
	if self, err := os.Executable(); err == nil && self != "" {
		realSelf := canonicalPath(self)
		readFiles = append(readFiles, self)
		if realSelf != self {
			readFiles = append(readFiles, realSelf)
		}
	}
	return readTrees, readFiles
}

func addIsolatedExecutableRoot(target string, readTrees, readFiles *[]string) {
	real := canonicalPath(target)
	*readFiles = append(*readFiles, target)
	if real != target {
		*readFiles = append(*readFiles, real)
	}
	dir := filepath.Dir(real)
	if !isolatedBroadDir(dir) {
		*readTrees = append(*readTrees, dir)
	}
	if filepath.Base(dir) == "bin" {
		pkg := filepath.Dir(dir)
		if !isolatedBroadDir(pkg) && (isolatedHasFile(filepath.Join(pkg, "package.json")) || isolatedHasFile(filepath.Join(pkg, "codex-package.json"))) {
			*readTrees = append(*readTrees, pkg)
		}
	}
}

func isolatedHasFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func isolatedBroadDir(dir string) bool {
	if dir == "" {
		return true
	}
	clean := canonicalPath(filepath.Clean(dir))
	for _, broad := range []string{"/", "/tmp", "/private/tmp", "/var", "/var/tmp", "/usr", "/usr/local", "/opt", "/opt/homebrew", "/bin", "/sbin", "/lib", "/lib64", "/etc"} {
		if clean == broad || clean == canonicalPath(broad) {
			return true
		}
	}
	if tmp := os.TempDir(); tmp != "" && (clean == filepath.Clean(tmp) || clean == canonicalPath(tmp)) {
		return true
	}
	if gotmp := os.Getenv("GOTMPDIR"); gotmp != "" && (clean == filepath.Clean(gotmp) || clean == canonicalPath(gotmp)) {
		return true
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" && (clean == filepath.Clean(home) || clean == canonicalPath(home)) {
		return true
	}
	return false
}
