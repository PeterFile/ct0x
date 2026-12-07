//go:build linux

package provider

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"agentworkspace/internal/proc"
)

func discoverLinuxToolchainRoots(overrideGoRoot string, protected []string) []string {
	blocked := append([]string(nil), protected...)
	if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) {
		cargoHome := os.Getenv("CARGO_HOME")
		if cargoHome == "" {
			cargoHome = filepath.Join(home, ".cargo")
		} else if abs, err := filepath.Abs(cargoHome); err == nil {
			cargoHome = abs
		}
		if filepath.IsAbs(cargoHome) {
			blocked = append(blocked, cargoHome)
			if real, err := filepath.EvalSymlinks(cargoHome); err == nil {
				blocked = append(blocked, real)
			}
		}
	}

	paths := filepath.SplitList(proc.UserPath())
	var candidates []string
	goRoot := overrideGoRoot
	if goRoot == "" {
		if goBin := proc.ToolIn("go", paths); goBin != "" {
			if real, err := filepath.EvalSymlinks(goBin); err == nil {
				goRoot = filepath.Dir(filepath.Dir(real))
			}
		}
	}
	if goRoot == "" {
		goRoot = runtime.GOROOT()
	}
	if goRoot != "" {
		if info, err := os.Stat(filepath.Join(goRoot, "bin", "go")); err == nil && info.Mode().IsRegular() {
			candidates = append(candidates, goRoot)
		}
	}

	for _, name := range []string{"node", "npm", "pnpm", "python3", "cargo", "rustc", "rg", "git"} {
		tool := proc.ToolIn(name, paths)
		if tool == "" {
			continue
		}
		resolved, err := filepath.EvalSymlinks(tool)
		if err != nil {
			continue
		}
		if name == "rustc" {
			if sysroot := linuxRustSysroot(resolved); sysroot != "" {
				candidates = append(candidates, sysroot)
			}
		}
		dir := filepath.Dir(resolved)
		if filepath.Base(dir) != "bin" {
			continue
		}
		candidates = append(candidates, filepath.Dir(dir))
	}

	seen := make(map[string]struct{}, len(candidates))
	var roots []string
	for _, candidate := range candidates {
		root, err := filepath.EvalSymlinks(candidate)
		if err != nil || !linuxToolchainRootAllowed(root, blocked) {
			continue
		}
		if _, ok := seen[root]; ok {
			continue
		}
		seen[root] = struct{}{}
		roots = append(roots, root)
	}
	slices.Sort(roots)
	return roots
}

func linuxRustSysroot(rustc string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, rustc, "--print", "sysroot")
	cmd.WaitDelay = 500 * time.Millisecond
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

func linuxToolchainRootAllowed(root string, blocked []string) bool {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return false
	}
	switch root {
	case "/", "/usr", "/bin", "/sbin", "/lib", "/lib64", "/tmp", "/var", "/home", "/root":
		return false
	}
	if home, err := os.UserHomeDir(); err == nil && root == home {
		return false
	}
	for _, reserved := range []string{"/.agent-workspace", "/proc", "/dev", "/sys", "/etc"} {
		if nativeControlOverlap(root, reserved) {
			return false
		}
	}
	for _, item := range blocked {
		if nativeControlOverlap(root, item) {
			return false
		}
	}
	if bin, err := os.Stat(filepath.Join(root, "bin")); err != nil || !bin.IsDir() {
		return false
	}
	return true
}
