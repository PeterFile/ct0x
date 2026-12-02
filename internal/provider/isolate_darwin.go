package provider

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func isolatedCommand(path string, args, writable, protected []string) *exec.Cmd {
	var profile strings.Builder
	profile.WriteString("(version 1)(allow default)")
	for _, root := range protected {
		for _, target := range []string{root, canonicalPath(root)} {
			profile.WriteString("(deny file-write* (subpath " + strconv.Quote(target) + "))")
		}
	}
	return exec.Command("/usr/bin/sandbox-exec", append([]string{"-p", profile.String(), path}, args...)...)
}

func canonicalPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return path
}

func piProbeIsolatedCommand(path string, args []string, dir string) *exec.Cmd {
	profile := "(version 1)(allow default)(deny network*)(deny file-write*)(allow file-write* (subpath " +
		strconv.Quote(canonicalPath(dir)) + "))"
	return exec.Command("/usr/bin/sandbox-exec", append([]string{"-p", profile, path}, args...)...)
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

func piIsolatedCommand(path string, args, writable, protected []string, home, authTarget string) *exec.Cmd {
	return isolatedCommand(path, args, writable, protected)
}
