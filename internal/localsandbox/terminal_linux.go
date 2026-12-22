//go:build linux && (amd64 || arm64)

package localsandbox

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"

	"agentworkspace/internal/localpty"
	"golang.org/x/sys/unix"
)

const terminalChildArg = "agent-workspace-terminal-child"

func init() {
	if len(os.Args) < 2 || os.Args[0] != helperPath || os.Args[1] != terminalChildArg {
		return
	}
	runtime.LockOSThread()
	if len(os.Args) != 4 || runTerminalChild(os.Args[2], os.Args[3]) != nil {
		os.Exit(125)
	}
	os.Exit(126)
}

func runTerminalChild(work, executable string) error {
	if !filepath.IsAbs(work) || !filepath.IsAbs(executable) || filepath.Dir(work) != filepath.Dir(executable) {
		return unix.EINVAL
	}
	abi, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if errno != 0 || abi < 6 || abi > 255 {
		return ErrUnavailable
	}
	if err := ApplyOffline(work, executable, true); err != nil {
		return err
	}
	foreground, err := unix.IoctlGetInt(0, unix.TIOCGPGRP)
	if err != nil || foreground != os.Getpid() {
		return ErrUnavailable
	}
	if n, err := unix.Write(3, []byte{byte(abi)}); err != nil || n != 1 {
		return ErrUnavailable
	}
	_ = unix.Close(3)
	var permit [1]byte
	if n, err := unix.Read(4, permit[:]); err != nil || n != 1 || permit[0] != permitByte {
		return ErrUnavailable
	}
	_ = unix.Close(4)
	return unix.Exec(executable, []string{executable}, []string{"HOME=" + work, "TMPDIR=" + work, "TERM=xterm-256color", "LANG=C", "LC_ALL=C"})
}

func runTerminalHelper(fd, pidfd int, plan launchPlan, receipt Receipt) error {
	size := *plan.Terminal
	if !size.valid() {
		return unix.EINVAL
	}
	master, slave, err := localpty.Open()
	if err != nil {
		return err
	}
	defer master.Close()
	defer slave.Close()
	if err := localpty.Resize(master, size.Rows, size.Cols); err != nil {
		return err
	}
	if plan.PolicyTerminal {
		plan.IsolateCompanion = true
		return runPolicyHelper(fd, pidfd, plan, receipt, func(child *exec.Cmd) error {
			child.Stdin, child.Stdout, child.Stderr = slave, slave, slave
			child.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
			child.Env = append(child.Env, "TERM=xterm-256color")
			if err := child.Start(); err != nil {
				return err
			}
			_ = slave.Close()
			return superviseTerminal(master, child)
		})
	}
	ready, childReady, err := os.Pipe()
	if err != nil {
		return err
	}
	defer ready.Close()
	defer childReady.Close()
	childPermit, permit, err := os.Pipe()
	if err != nil {
		return err
	}
	defer permit.Close()
	defer childPermit.Close()
	child := exec.Command(helperPath, terminalChildArg, plan.WorkingDirectory.Path, plan.Executable.Path)
	child.Stdin, child.Stdout, child.Stderr = slave, slave, slave
	child.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	child.ExtraFiles = []*os.File{childReady, childPermit}
	if err := child.Start(); err != nil {
		return err
	}
	_ = slave.Close()
	_ = childReady.Close()
	_ = childPermit.Close()
	started := false
	defer func() {
		if !started {
			_ = permit.Close()
			_ = child.Process.Kill()
			_ = child.Wait()
		}
	}()
	if err := ready.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	var abi [1]byte
	if _, err := io.ReadFull(ready, abi[:]); err != nil || abi[0] < 6 {
		return fmt.Errorf("终端子进程未确认内核隔离")
	}
	receipt.LandlockABI = int(abi[0])
	env, err := authorizeHelper(fd, pidfd, receipt)
	if err != nil {
		return err
	}
	if len(env) != 0 {
		return fmt.Errorf("终端沙箱收到意外的启动环境")
	}
	if _, err := permit.Write([]byte{permitByte}); err != nil {
		return err
	}
	_ = permit.Close()
	started = true
	return superviseTerminal(master, child)
}

func superviseTerminal(master *os.File, child *exec.Cmd) error {
	var wire sync.Mutex
	encoder := json.NewEncoder(os.Stdout)
	send := func(event TerminalEvent) error {
		wire.Lock()
		defer wire.Unlock()
		return encoder.Encode(event)
	}
	done := make(chan struct{})
	defer close(done)
	var cancel sync.Once
	stopping := make(chan struct{})
	stop := func() {
		cancel.Do(func() {
			if child.Process.Signal(syscall.SIGTERM) != nil {
				return
			}
			close(stopping)
			go func() {
				select {
				case <-done:
				case <-time.After(time.Second):
					_ = child.Process.Kill()
				}
			}()
		})
	}
	go func() {
		scanner := TerminalFrames(os.Stdin)
		for scanner.Scan() {
			var command TerminalCommand
			if DecodeTerminalFrame(scanner.Bytes(), &command) != nil || command.Sequence == 0 {
				break
			}
			var err error
			switch command.Kind {
			case "input":
				if len(command.Data) == 0 || len(command.Data) > 4096 || command.Size != (TerminalSize{}) {
					err = unix.EINVAL
				} else {
					err = localpty.Input(context.Background(), master, command.Data)
				}
			case "resize":
				if !command.Size.valid() || len(command.Data) != 0 {
					err = unix.EINVAL
				} else {
					err = localpty.Resize(master, command.Size.Rows, command.Size.Cols)
				}
			case "cancel":
				stop()
			default:
				err = unix.EINVAL
			}
			if send(TerminalEvent{Kind: "ack", Sequence: command.Sequence, Failed: err != nil}) != nil {
				break
			}
		}
		stop()
	}()
	output := make(chan struct{})
	go func() {
		err := localpty.Output(master, func(data []byte) { _ = send(TerminalEvent{Kind: "output", Data: data}) })
		_ = send(TerminalEvent{Kind: "stream_closed", Failed: err != nil})
		close(output)
	}()
	_ = child.Wait()
	select {
	case <-output:
	case <-time.After(time.Second):
		_ = master.Close()
		<-output
	}
	exit := TerminalEvent{Kind: "exit"}
	if child.ProcessState == nil {
		return fmt.Errorf("无法确认终端子进程退出")
	}
	if status, ok := child.ProcessState.Sys().(syscall.WaitStatus); ok {
		if status.Signaled() {
			exit.Signal = int(status.Signal())
		} else {
			code := status.ExitStatus()
			exit.Code = &code
		}
	}
	select {
	case <-stopping:
		exit.Cancelled = exit.Signal == int(syscall.SIGTERM) || exit.Signal == int(syscall.SIGKILL)
	default:
	}
	return send(exit)
}
