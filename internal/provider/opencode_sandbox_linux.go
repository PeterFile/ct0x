//go:build linux && amd64

package provider

import (
	"debug/elf"
	"os"

	"golang.org/x/sys/unix"
)

func openCodeSandboxAvailable() bool {
	_, err := os.Stat("/usr/bin/bwrap")
	abi, _, denied := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	return err == nil && denied == 0 && abi >= 6 && offlineUnprivileged()
}

func openCodeExecutableFormat(file *os.File) bool {
	program, err := elf.NewFile(file)
	if err != nil {
		return false
	}
	defer program.Close()
	return program.Class == elf.ELFCLASS64 && program.Machine == elf.EM_X86_64 &&
		(program.Type == elf.ET_EXEC || program.Type == elf.ET_DYN)
}
