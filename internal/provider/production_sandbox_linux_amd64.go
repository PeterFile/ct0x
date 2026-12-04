//go:build linux && amd64

package provider

import "debug/elf"

const offlineELFMachine = elf.EM_X86_64
