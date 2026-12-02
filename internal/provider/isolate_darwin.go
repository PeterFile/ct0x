package provider

import (
	"errors"
	"golang.org/x/sys/unix"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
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

func preparePiHome(dir, source string, probe bool) (string, string, func(), error) {
	target, err := filepath.EvalSymlinks(filepath.Join(source, "auth.json"))
	if err != nil && !os.IsNotExist(err) {
		return "", "", nil, err
	}
	home := filepath.Join(dir, "pi-home")
	if err := os.Mkdir(home, 0700); err != nil {
		return "", "", nil, err
	}
	if target == "" || probe {
		if target != "" {
			if err := os.Symlink(target, filepath.Join(home, "auth.json")); err != nil {
				os.RemoveAll(home)
				return "", "", nil, err
			}
		}
		return home, target, func() { os.RemoveAll(home) }, nil
	}
	err = os.Link(target, filepath.Join(home, "auth.json"))
	if err != nil && errors.Is(err, syscall.EXDEV) {
		os.RemoveAll(home)
		tmp := "/private/tmp"
		var stat unix.Statfs_t
		if unix.Statfs(target, &stat) == nil {
			volume := unix.ByteSliceToString(stat.Mntonname[:])
			if volume != "/" && volume != "/System/Volumes/Data" {
				tmp = filepath.Join(volume, "tmp")
			}
		}
		home, err = os.MkdirTemp(tmp, "agent-workspace-pi-")
		if err != nil {
			return "", "", nil, err
		}
		err = os.Link(target, filepath.Join(home, "auth.json"))
	}
	if err != nil {
		os.RemoveAll(home)
		return "", "", nil, err
	}
	return home, target, func() { os.RemoveAll(home) }, nil
}

func piIsolatedCommand(path string, args, writable, protected []string, home, authTarget string, probe bool) *exec.Cmd {
	return isolatedCommand(path, args, writable, protected)
}
