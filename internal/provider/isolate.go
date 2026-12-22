package provider

import (
	"os"
	"path/filepath"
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

func isolatedInstallRoots(files []executableFile) (readTrees, readFiles []string) {
	for _, file := range files {
		real := canonicalPath(file.path)
		readFiles = append(readFiles, file.path)
		if real != file.path {
			readFiles = append(readFiles, real)
		}
		if dir := filepath.Dir(real); !isolatedBroadDir(dir) {
			readTrees = append(readTrees, dir)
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
