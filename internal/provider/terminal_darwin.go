package provider

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/localpty"
)

func terminalSandboxAvailable() bool { return offlineSandboxAvailable() }

func launchTerminal(ctx context.Context, capsule offlineCapsule, size domain.TerminalSize, callbacks terminalLaunchCallbacks) (domain.TerminalProcess, error) {
	released := false
	defer func() {
		if !released {
			capsule.cleanup()
		}
	}()
	master, slave, err := localpty.Open()
	if err != nil {
		return nil, err
	}
	defer slave.Close()
	defer func() {
		if !released {
			_ = master.Close()
		}
	}()
	if err := localpty.Resize(master, size.Rows, size.Cols); err != nil {
		return nil, err
	}
	cmd, err := offlineSeatbeltCommand(capsule.root, capsule.work, capsule.executable, slave.Name())
	if err != nil {
		return nil, err
	}
	cmd.Dir, cmd.Env = capsule.work, capsule.env(true)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	gate, permit, err := prepareLaunchGate(cmd)
	if err != nil {
		return nil, err
	}
	defer permit.Close()
	err = cmd.Start()
	_ = gate.Close()
	if err != nil {
		return nil, err
	}
	_ = slave.Close()
	defer func() {
		if !released {
			_ = permit.Close()
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	id, err := identify(cmd.Process.Pid)
	if err != nil || id.PGID != cmd.Process.Pid || id.StartedAt == "" || id.BootID == "" {
		return nil, domain.Unavailable
	}
	if err := callbacks.bind(cmd.Process.Pid, domain.TerminalLease{Process: id}); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := permit.Write([]byte{1}); err != nil {
		return nil, err
	}
	released = true
	child := &darwinTerminal{master: master, cmd: cmd, identity: id, done: make(chan struct{}), stopping: make(chan struct{})}
	go child.run(ctx, capsule, callbacks.TerminalCallbacks)
	return child, nil
}

type darwinTerminal struct {
	master   *os.File
	cmd      *exec.Cmd
	identity domain.ProcessIdentity
	done     chan struct{}
	stopping chan struct{}
	mu       sync.Mutex
	output   domain.TerminalExit
}

func (t *darwinTerminal) Input(ctx context.Context, data []byte) error {
	return localpty.Input(ctx, t.master, data)
}

func (t *darwinTerminal) Resize(ctx context.Context, size domain.TerminalSize) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return localpty.Resize(t.master, size.Rows, size.Cols)
}

func (t *darwinTerminal) Cancel(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	select {
	case <-t.done:
		return domain.PreconditionFailed
	case <-t.stopping:
		return nil
	default:
	}
	if live, err := identify(t.identity.PID); err != nil || live != t.identity {
		return domain.PreconditionFailed
	}
	if err := t.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		return err
	}
	close(t.stopping)
	return nil
}

func (t *darwinTerminal) Wait() domain.TerminalExit {
	<-t.done
	return t.output
}

func (t *darwinTerminal) run(ctx context.Context, capsule offlineCapsule, callbacks domain.TerminalCallbacks) {
	defer close(t.done)
	defer t.master.Close()
	waited := make(chan error, 1)
	go func() { waited <- t.cmd.Wait() }()
	output := make(chan error, 1)
	go func() { output <- localpty.Output(t.master, callbacks.Output) }()
	stop, shutdown := t.stopping, ctx.Done()
	var outputComplete bool
	var kill, abort <-chan time.Time
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		select {
		case waitErr := <-waited:
			if output != nil {
				select {
				case err := <-output:
					outputComplete = err == nil
				case <-time.After(time.Second):
				}
			}
			if errors.Is(syscall.Kill(-t.identity.PGID, 0), syscall.ESRCH) {
				t.output = terminalExit(t.cmd, waitErr)
				t.output.Drained = true
				t.output.OutputComplete = outputComplete
				select {
				case <-t.stopping:
					t.output.Cancelled = t.output.Signal == int(syscall.SIGTERM) || t.output.Signal == int(syscall.SIGKILL)
				default:
				}
				capsule.cleanup()
			}
			return
		case err := <-output:
			outputComplete = err == nil
			output = nil
			callbacks.Disconnected()
		case <-shutdown:
			shutdown = nil
			if t.Cancel(context.Background()) != nil {
				timer = time.NewTimer(2 * time.Second)
				abort = timer.C
			}
		case <-stop:
			stop = nil
			timer = time.NewTimer(time.Second)
			kill = timer.C
		case <-kill:
			kill = nil
			if live, err := identify(t.identity.PID); err == nil && live == t.identity {
				_ = t.cmd.Process.Kill()
			}
			timer.Reset(2 * time.Second)
			abort = timer.C
		case <-abort:
			return
		}
	}
}

func terminalExit(cmd *exec.Cmd, waitErr error) domain.TerminalExit {
	if cmd.ProcessState != nil {
		if status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return domain.TerminalExit{Signal: int(status.Signal())}
		}
		if code := cmd.ProcessState.ExitCode(); code >= 0 {
			return domain.TerminalExit{Code: &code}
		}
	}
	if waitErr != nil {
		return domain.TerminalExit{Reason: "子进程未报告退出状态"}
	}
	return domain.TerminalExit{}
}
