package provider

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func isolatedCommand(path string, args, readOnly, writable, protected []string) *exec.Cmd {
	return exec.Command("/usr/bin/sandbox-exec", append([]string{"-p", darwinIsolatedProfile(path, readOnly, writable, protected, true, true), path}, args...)...)
}

func piIsolatedCommand(path string, args, readOnly, writable, protected []string, home, authTarget string) *exec.Cmd {
	return exec.Command("/usr/bin/sandbox-exec", append([]string{"-p", darwinIsolatedProfile(path, readOnly, writable, protected, true, false), path}, args...)...)
}

func piProbeIsolatedCommand(path string, args []string, dir, source string) *exec.Cmd {
	var readOnly, protected []string
	if source != "" {
		readOnly = append(readOnly, source)
		protected = append(protected, source)
		for _, name := range []string{"settings.json", "models.json", "auth.json"} {
			if target, err := filepath.EvalSymlinks(filepath.Join(source, name)); err == nil {
				readOnly = append(readOnly, target)
				protected = append(protected, target)
			}
		}
	}
	for _, name := range []string{"auth.json", "settings.json", "models.json"} {
		protected = append(protected, filepath.Join(dir, "pi-home", name))
	}
	profile := darwinIsolatedProfile(path, readOnly, []string{dir}, protected, false, false)
	return exec.Command("/usr/bin/sandbox-exec", append([]string{"-p", profile, path}, args...)...)
}

func darwinIsolatedProfile(path string, readOnly, writable, protected []string, allowNetwork, allowPreferences bool) string {
	readTrees := []string{"/System", "/Library/Apple/System/Library", "/usr/lib", "/usr/bin", "/bin", "/private/etc", "/etc", "/dev", "/usr/share/icu"}
	readFiles := []string{"/", "/System/Volumes/Data", "/var", "/private/var/select", "/private/var/select/sh", "/tmp"}
	execTrees := []string{"/System", "/usr/bin", "/bin"}

	installTrees, installFiles := isolatedInstallRoots(path)
	readTrees = append(readTrees, installTrees...)
	execTrees = append(execTrees, installTrees...)
	readFiles = append(readFiles, installFiles...)
	execFiles := slices.Clone(installFiles)

	addReadTarget := func(p string) {
		if p == "" {
			return
		}
		for _, candidate := range []string{p, canonicalPath(p)} {
			if candidate == "" {
				continue
			}
			if info, err := os.Stat(candidate); err == nil && info.IsDir() {
				readTrees = append(readTrees, candidate)
			} else {
				readFiles = append(readFiles, candidate)
			}
		}
	}
	for _, p := range readOnly {
		addReadTarget(p)
	}
	var writeTrees []string
	for _, p := range writable {
		if p == "" {
			continue
		}
		for _, candidate := range []string{p, canonicalPath(p)} {
			if candidate == "" {
				continue
			}
			readTrees = append(readTrees, candidate)
			writeTrees = append(writeTrees, candidate)
		}
	}
	var denyWrites []string
	for _, p := range protected {
		if p == "" {
			continue
		}
		denyWrites = append(denyWrites, p, canonicalPath(p))
	}

	for _, timezone := range []string{"/private/var/db/timezone/zoneinfo", "/private/etc/localtime"} {
		real, err := filepath.EvalSymlinks(timezone)
		if err == nil {
			readFiles = append(readFiles, timezone)
			for parent := filepath.Dir(real); parent != "/" && parent != "."; parent = filepath.Dir(parent) {
				readFiles = append(readFiles, parent)
			}
			if info, err := os.Stat(real); err == nil && info.IsDir() {
				readTrees = append(readTrees, real)
			} else {
				readFiles = append(readFiles, real)
			}
		}
	}
	if allowNetwork {
		readFiles = append(readFiles, "/private/var/run/mDNSResponder")
	}

	ancestors := append(slices.Clone(readTrees), readFiles...)
	for _, root := range ancestors {
		if root == "" {
			continue
		}
		for parent := filepath.Dir(root); parent != "/" && parent != "."; parent = filepath.Dir(parent) {
			readFiles = append(readFiles, parent)
		}
	}

	var profile strings.Builder
	profile.WriteString("(version 1)\n(deny default)\n")
	profile.WriteString("(allow sysctl-read)\n(allow process-fork)\n(allow file-read-metadata)\n")
	profile.WriteString("(allow process-info* (target same-sandbox))\n(allow signal (target same-sandbox))\n")
	if allowPreferences {
		profile.WriteString("(allow mach-lookup (global-name \"com.apple.cfprefsd.daemon\") (global-name \"com.apple.cfprefsd.agent\") (local-name \"com.apple.cfprefsd.agent\"))\n")
		profile.WriteString("(allow ipc-posix-shm-read* (ipc-posix-name-prefix \"apple.cfprefs.\"))\n")
		profile.WriteString("(allow user-preference-read (preference-domain \"com.openai.codex\"))\n")
	}
	if allowNetwork {
		profile.WriteString("(allow system-socket)\n(allow network-outbound)\n")
		profile.WriteString("(allow mach-lookup (global-name \"com.apple.SystemConfiguration.configd\") (global-name \"com.apple.SystemConfiguration.DNSConfiguration\") (global-name \"com.apple.networkd\") (global-name \"com.apple.trustd.agent\") (global-name \"com.apple.SecurityServer\") (global-name \"com.apple.dnssd.service\"))\n")
	}
	darwinFileRule(&profile, "allow", "process-exec", "subpath", execTrees)
	darwinFileRule(&profile, "allow", "process-exec", "literal", execFiles)
	darwinFileRule(&profile, "allow", "file-read*", "subpath", readTrees)
	darwinFileRule(&profile, "allow", "file-read*", "literal", readFiles)
	darwinFileRule(&profile, "allow", "file-write*", "subpath", writeTrees)
	darwinFileRule(&profile, "allow", "file-write*", "literal", []string{"/dev/null"})
	darwinFileRule(&profile, "deny", "file-write*", "subpath", denyWrites)
	return profile.String()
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
	if target == "" {
		return home, "", func() { os.RemoveAll(home) }, nil
	}
	err = os.Link(target, filepath.Join(home, "auth.json"))
	if errors.Is(err, syscall.EXDEV) {
		tmp := "/private/tmp"
		var stat unix.Statfs_t
		if unix.Statfs(target, &stat) == nil {
			volume := unix.ByteSliceToString(stat.Mntonname[:])
			if volume != "/" && volume != "/System/Volumes/Data" {
				tmp = filepath.Join(volume, "tmp")
			}
		}
		var alternate string
		alternate, err = os.MkdirTemp(tmp, "agent-workspace-pi-")
		if err == nil {
			err = os.Link(target, filepath.Join(alternate, "auth.json"))
			if err == nil {
				os.RemoveAll(home)
				home = alternate
			} else {
				os.RemoveAll(alternate)
			}
		}
	}
	if err != nil {
		os.RemoveAll(home)
		return "", "", nil, err
	}
	return home, target, func() { os.RemoveAll(home) }, nil
}
