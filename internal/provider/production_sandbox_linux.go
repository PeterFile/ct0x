//go:build linux && (amd64 || arm64)

package provider

import (
	"context"
	"debug/elf"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"agentworkspace/internal/localsandbox"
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

func policyExecutableFormat(file *os.File) bool {
	executable, err := elf.NewFile(file)
	if err != nil {
		return false
	}
	defer executable.Close()
	return executable.Class == elf.ELFCLASS64 && executable.Machine == offlineELFMachine &&
		(executable.Type == elf.ET_EXEC || executable.Type == elf.ET_DYN)
}

func policySandboxCommand(dir, privateDir, workDir, binary string, extraReadTrees, extraWriteTrees, _ []string, env []string, proxySock string, proxyPort uint16, envFile string) (*exec.Cmd, error) {
	spec := localsandbox.Spec{
		WorkingDir:    workDir,
		PrivateDir:    privateDir,
		ReadOnlyRoots: extraReadTrees,
		WritableRoots: extraWriteTrees,
	}
	var cmd *exec.Cmd
	var err error
	if proxySock != "" && proxyPort != 0 {
		cmd, err = localsandbox.CommandWithPrivateLoopback(binary, nil, spec, localsandbox.PrivateLoopback{
			Socket:  proxySock,
			Port:    proxyPort,
			EnvFile: envFile,
			Tunnel:  true,
		})
	} else {
		cmd, err = localsandbox.Command(binary, nil, spec)
	}
	if err != nil {
		return nil, err
	}
	cmd.Dir = workDir
	return cmd, nil
}

type sandboxFence struct {
	attestation *localsandbox.Attestation
	env         []string
}

func attachPolicySandboxFence(cmd *exec.Cmd) (*sandboxFence, error) {
	if cmd == nil || cmd.Path != "/usr/bin/bwrap" {
		return nil, nil
	}
	att, err := localsandbox.Attach(cmd)
	if err != nil {
		return nil, err
	}
	return &sandboxFence{attestation: att}, nil
}

func (f *sandboxFence) armAndPermit(ctx context.Context, check func() error) error {
	if f == nil || f.attestation == nil {
		return nil
	}
	startup, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := f.attestation.Ready(startup); err != nil {
		return err
	}
	if check != nil {
		if err := check(); err != nil {
			return err
		}
	}
	return f.attestation.PermitWithEnvironment(f.env)
}

func (f *sandboxFence) drained() bool {
	if f == nil || f.attestation == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if alive, err := f.attestation.Alive(); err != nil || (alive && f.attestation.Stop() != nil) {
		return false
	}
	return f.attestation.Drained(ctx) == nil
}

func (f *sandboxFence) close() {
	if f != nil && f.attestation != nil {
		_ = f.attestation.Close()
	}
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
