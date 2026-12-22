//go:build linux && amd64

package provider

import (
	"debug/elf"
	"net"
	"os"
)

func openCodeSandboxAvailable() bool {
	_, err := os.Stat("/usr/bin/bwrap")
	return err == nil && offlineSandboxAvailable()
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

func listenOpenCodeModelSocket(dir string) (*net.UnixListener, error) {
	return listenAdapterSocket(dir, openCodeModelSocket)
}
