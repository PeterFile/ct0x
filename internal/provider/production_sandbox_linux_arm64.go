//go:build linux && arm64

package provider

import (
	"debug/elf"

	"golang.org/x/sys/unix"
)

const offlineELFMachine = elf.EM_AARCH64
const offlineAuditArch = unix.AUDIT_ARCH_AARCH64

func offlinePlatformSyscalls() []uint32 { return nil }
