//go:build linux && arm64

package localsandbox

import "golang.org/x/sys/unix"

const offlineAuditArch = unix.AUDIT_ARCH_AARCH64

func offlinePlatformSyscalls() []uint32 { return nil }
