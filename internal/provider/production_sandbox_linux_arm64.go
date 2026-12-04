//go:build linux && arm64

package provider

import "debug/elf"

const offlineELFMachine = elf.EM_AARCH64
