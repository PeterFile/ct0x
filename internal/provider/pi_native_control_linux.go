package provider

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"agentworkspace/internal/domain"

	"golang.org/x/sys/unix"
)

const (
	nativePiModelCA = "/.agent-workspace/pi-test-ca.pem"
	nativePiProfile = "/.agent-workspace/pi-profile"
)

func addNativePiSystemFiles(plan *nativeControlPlan) error {
	for _, path := range []string{"/usr", "/bin", "/sbin", "/lib", "/lib64", "/etc/ssl/certs", "/etc/ld.so.cache", "/etc/passwd", "/etc/group", "/etc/nsswitch.conf"} {
		var st unix.Stat_t
		err := unix.Lstat(path, &st)
		if errors.Is(err, unix.ENOENT) || (err == nil && st.Mode&unix.S_IFMT == unix.S_IFLNK) {
			continue
		}
		if err != nil {
			return err
		}
		kind := st.Mode & unix.S_IFMT
		access := uint64(nativeControlFileRead)
		if kind == unix.S_IFDIR {
			access = nativeControlDirRead
		} else if kind != unix.S_IFREG {
			return domain.Forbidden
		}
		if err := plan.add(path, path, kind, access, false); err != nil {
			return err
		}
	}
	return nil
}

func addNativePiLoader(plan *nativeControlPlan, interpreter string) error {
	loader, err := filepath.EvalSymlinks(interpreter)
	if err != nil {
		return err
	}
	systemLoader := strings.HasPrefix(loader, "/usr/lib/") || strings.HasPrefix(loader, "/usr/lib64/") ||
		strings.HasPrefix(loader, "/lib/") || strings.HasPrefix(loader, "/lib64/")
	if !systemLoader || filepath.Base(loader) != filepath.Base(interpreter) {
		return domain.Forbidden
	}
	var identity unix.Stat_t
	if err := unix.Lstat(loader, &identity); err != nil {
		return err
	}
	if identity.Uid != 0 || identity.Mode&0022 != 0 {
		return domain.Forbidden
	}
	if err := plan.add(loader, loader, unix.S_IFREG, nativeControlFileExec, false); err != nil {
		return err
	}
	added := plan.Mounts[len(plan.Mounts)-1]
	if added.Device != uint64(identity.Dev) || added.Inode != identity.Ino {
		return domain.Forbidden
	}
	return nil
}

func stageNativePiFile(plan *nativeControlPlan, stage, name, target string, data []byte) error {
	file := filepath.Join(stage, name)
	if err := os.WriteFile(file, data, 0400); err != nil {
		return err
	}
	return plan.add(file, target, unix.S_IFREG, nativeControlFileRead, false)
}
