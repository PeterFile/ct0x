package provider

import (
	"io"
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

const launchGateArg = "agent-workspace-provider-launch-gate"

func init() {
	if len(os.Args) < 5 || os.Args[1] != launchGateArg {
		return
	}
	fd, err := strconv.Atoi(os.Args[2])
	if err != nil || fd < 3 {
		os.Exit(125)
	}
	gate := os.NewFile(uintptr(fd), "provider-launch-gate")
	var permit [1]byte
	_, err = io.ReadFull(gate, permit[:])
	gate.Close()
	if err != nil || permit[0] != 1 {
		os.Exit(0)
	}
	_ = syscall.Exec(os.Args[3], os.Args[4:], os.Environ())
	os.Exit(126)
}

func prepareLaunchGate(cmd *exec.Cmd) (gate, permit *os.File, err error) {
	launcher, err := os.Executable()
	if err != nil {
		return nil, nil, err
	}
	gate, permit, err = os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	fd := strconv.Itoa(3 + len(cmd.ExtraFiles))
	cmd.Path, cmd.Args = launcher, append([]string{launcher, launchGateArg, fd, cmd.Path}, cmd.Args...)
	cmd.ExtraFiles = append(cmd.ExtraFiles, gate)
	return gate, permit, nil
}
