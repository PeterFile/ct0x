package provider

import (
	"context"
	"debug/macho"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

func offlineSandboxAvailable() bool {
	info, err := os.Stat("/usr/bin/sandbox-exec")
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0
}

func offlineExecutableFormat(file *os.File) bool {
	executable, err := macho.NewFile(file)
	if err != nil {
		return false
	}
	defer executable.Close()
	return executable.Type == macho.TypeExec &&
		((runtime.GOARCH == "arm64" && executable.Cpu == macho.CpuArm64) ||
			(runtime.GOARCH == "amd64" && executable.Cpu == macho.CpuAmd64))
}

func policyExecutableFormat(file *os.File) bool {
	return offlineExecutableFormat(file)
}

func policySandboxCommand(dir, privateDir, workDir, binary string, extraReadTrees, extraWriteTrees, loopbackPorts, env []string, _ string, _ uint16, _ string) (*exec.Cmd, error) {
	readTrees := append([]string{dir, privateDir}, extraReadTrees...)
	writeTrees := append([]string{privateDir}, extraWriteTrees...)
	profile := darwinNativeProfile{
		readTrees:  readTrees,
		readFiles:  []string{binary},
		writeTrees: writeTrees,
		execFiles:  []string{binary},
		loopback:   loopbackPorts,
	}
	return profile.sandboxedCommand(filepath.Join(dir, "policy.sb"), binary, workDir, env, nil)
}

type sandboxFence struct{}

func attachPolicySandboxFence(*exec.Cmd) (*sandboxFence, error) { return nil, nil }
func (*sandboxFence) armAndPermit(context.Context, func() error) error { return nil }
func (*sandboxFence) drained() bool                                    { return true }
func (*sandboxFence) close()                                           {}

func offlineSandboxCommand(dir, work, binary string) (*exec.Cmd, error) {
	return offlineSeatbeltCommand(dir, work, binary, "")
}

func offlineSeatbeltCommand(dir, work, binary, terminal string) (*exec.Cmd, error) {
	rules := []string{
		"(version 1)",
		"(deny default)",
		"(allow process-exec (literal " + strconv.Quote(binary) + "))",
		"(allow process-info* (target same-sandbox))",
		"(allow sysctl-read)",
		"(allow file-read-metadata)",
		`(allow file-read-data (literal "/") (literal "/System/Volumes/Data") (regex #"^/$"))`,
		`(allow file-read* (subpath "/System/Library") (subpath "/Library/Apple/System/Library") (subpath "/usr/lib")` +
			` (literal "/dev/null") (literal "/dev/random") (literal "/dev/urandom") (subpath ` + strconv.Quote(dir) + "))",
		`(allow file-write* (literal "/dev/null") (subpath ` + strconv.Quote(work) + "))",
	}
	if terminal != "" {
		rules = append(rules, "(allow file-ioctl (literal "+strconv.Quote(terminal)+"))")
	}
	profile := strings.Join(rules, "\n")
	path := filepath.Join(dir, "policy.sb")
	if err := os.WriteFile(path, []byte(profile), 0400); err != nil {
		return nil, err
	}
	return exec.Command("/usr/bin/sandbox-exec", "-f", path, binary), nil
}
