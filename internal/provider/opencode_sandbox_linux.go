//go:build linux && amd64

package provider

import (
	"debug/elf"
	"net"
	"os"
	"path/filepath"
	"strconv"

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

func listenOpenCodeModelSocket(dir string) (*net.UnixListener, error) {
	parent, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	path := filepath.Join("/proc/self/fd", strconv.FormatUint(uint64(parent.Fd()), 10), openCodeModelSocket)
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	listener.SetUnlinkOnClose(false)
	return listener, nil
}
