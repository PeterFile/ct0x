//go:build linux && amd64

package provider

import (
	"debug/elf"

	"golang.org/x/sys/unix"
)

const offlineELFMachine = elf.EM_X86_64
const offlineAuditArch = unix.AUDIT_ARCH_X86_64

func offlinePlatformSyscalls() []uint32 {
	return []uint32{unix.SYS_ARCH_PRCTL, unix.SYS_OPEN, unix.SYS_STAT, unix.SYS_LSTAT, unix.SYS_POLL, unix.SYS_EPOLL_WAIT,
		unix.SYS_MKDIR, unix.SYS_RMDIR, unix.SYS_UNLINK, unix.SYS_RENAME, unix.SYS_LINK, unix.SYS_SYMLINK}
}
