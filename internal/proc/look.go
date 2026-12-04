package proc

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const lookSettle = 100 * time.Millisecond

type finder struct {
	goos   string
	getenv func(string) string
	system []string
	now    func() time.Time
	probe  func(context.Context, string) (string, error)

	mu     sync.Mutex
	looks  map[lookupKey]lookupResult
	probes map[probeKey]*probeAttempt
}

type lookupKey struct {
	name string
	all  bool
}

type lookupResult struct {
	stamp string
	paths []string
}

var host = finder{
	goos: runtime.GOOS, getenv: os.Getenv, system: systemDirsFor(runtime.GOOS),
	now: time.Now, probe: probeNativeVersion,
}

var toolName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.+-]*$`)

func executable(path string) os.FileInfo {
	info, err := os.Stat(path)
	if err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
		return info
	}
	return nil
}

func ToolIn(name string, dirs []string) string {
	if toolName.MatchString(name) {
		for _, dir := range absoluteDirs(dirs) {
			path := filepath.Join(dir, name)
			if executable(path) != nil {
				return path
			}
		}
	}
	return ""
}

func LookPath(name string) (string, error) { return host.lookPath(name) }

func (f *finder) lookPath(name string) (string, error) {
	if filepath.IsAbs(name) && executable(name) != nil {
		path := filepath.Clean(name)
		return f.unwrap(filepath.Base(path), path), nil
	}
	if toolName.MatchString(name) {
		for _, path := range f.lookup(lookupKey{name, false}, f.inheritedPath()) {
			if executable(path) != nil {
				return f.unwrap(name, path), nil
			}
		}
	}
	return "", &exec.Error{Name: name, Err: exec.ErrNotFound}
}

func FindTool(name string) string {
	if paths := FindTools(name); len(paths) > 0 {
		return paths[0]
	}
	return ""
}

func FindTools(name string) []string { return host.findTools(name) }

func (f *finder) findTools(name string) []string {
	if !toolName.MatchString(name) {
		return nil
	}
	var managed []string
	for _, manager := range f.managerDirs() {
		managed = append(managed, manager.toolBins(name, "")...)
	}
	dirs := absoluteDirs(slices.Concat(f.inheritedPath(), f.userBinDirs(), managed, f.system, f.homebrewBins(name)))
	var paths []string
	seen := map[string]bool{}
	for _, path := range f.lookup(lookupKey{name, true}, dirs) {
		path = f.resolveWrapper(name, path, false)
		tool, ok := inspectTool(name, path, false)
		if !ok {
			continue
		}
		key := tool.real
		if nativeTool(name) {
			if tool.shimTarget != "" {
				if tool.shimExecutable == "" {
					continue
				}
				key = tool.shimExecutable
			}
			path = key
		}
		if !seen[key] {
			paths = append(paths, path)
			seen[key] = true
		}
	}
	var standalone []string
	switch name {
	case "pi":
		standalone = f.piStandalonePaths()
	case "claude":
		standalone = f.claudeStandalonePaths()
	}
	for _, path := range standalone {
		if !seen[path] {
			paths = append(paths, path)
		}
	}
	return paths
}

func Forget() { host.forget() }

func (f *finder) forget() {
	f.mu.Lock()
	f.looks, f.probes = nil, nil
	f.mu.Unlock()
}

func (f *finder) lookup(key lookupKey, dirs []string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	stamp, settled := lookStamp(dirs, f.now())
	if cached, ok := f.looks[key]; ok && settled && cached.stamp == stamp {
		return cached.paths
	}
	var paths []string
	for _, dir := range dirs {
		path := filepath.Join(dir, key.name)
		if executable(path) != nil {
			paths = append(paths, path)
		}
	}
	if settled {
		if f.looks == nil {
			f.looks = make(map[lookupKey]lookupResult)
		}
		f.looks[key] = lookupResult{stamp, paths}
	} else {
		delete(f.looks, key)
	}
	return paths
}

func lookStamp(dirs []string, now time.Time) (string, bool) {
	var stamp strings.Builder
	settled := true
	for _, dir := range dirs {
		stamp.WriteString(dir)
		stamp.WriteByte(0)
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			stamp.WriteString(strconv.FormatInt(info.ModTime().UnixNano(), 10))
			if age := now.Sub(info.ModTime()); age >= 0 && age < lookSettle {
				settled = false
			}
		}
		stamp.WriteByte(0)
	}
	return stamp.String(), settled
}
