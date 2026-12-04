//go:build linux && (amd64 || arm64)

package provider

import (
	"agentworkspace/internal/localsandbox"
	"debug/elf"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
)

const offlineRunner = "agent-workspace-offline-adapter"

func offlineSandboxAvailable() bool { return localsandbox.OfflineAvailable() }

func offlineExecutableFormat(file *os.File) bool {
	executable, err := elf.NewFile(file)
	if err != nil {
		return false
	}
	defer executable.Close()
	if executable.Class != elf.ELFCLASS64 || executable.Machine != offlineELFMachine ||
		(executable.Type != elf.ET_EXEC && executable.Type != elf.ET_DYN) {
		return false
	}
	for _, program := range executable.Progs {
		if program.Type == elf.PT_INTERP {
			return false
		}
	}
	return true
}

func offlineSandboxCommand(dir, work, binary string) (*exec.Cmd, error) {
	return exec.Command("/proc/self/exe", offlineRunner, dir, work, binary), nil
}

func init() {
	if len(os.Args) < 2 || os.Args[1] != offlineRunner {
		return
	}
	runtime.LockOSThread()
	if len(os.Args) != 5 || filepath.Dir(os.Args[3]) != os.Args[2] || filepath.Dir(os.Args[4]) != os.Args[2] ||
		localsandbox.ApplyOffline(os.Args[3], os.Args[4], false) != nil {
		os.Exit(125)
	}
	_ = syscall.Exec(os.Args[4], []string{os.Args[4]}, os.Environ())
	os.Exit(126)
}
