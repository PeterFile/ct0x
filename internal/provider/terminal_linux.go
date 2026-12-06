//go:build linux && (amd64 || arm64)

package provider

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/localsandbox"
)

func terminalSandboxAvailable() bool {
	_, err := os.Stat("/usr/bin/bwrap")
	return err == nil && offlineSandboxAvailable()
}

func launchTerminal(ctx context.Context, capsule offlineCapsule, size domain.TerminalSize, callbacks terminalLaunchCallbacks) (domain.TerminalProcess, error) {
	released, retainCapsule := false, false
	defer func() {
		if !released && !retainCapsule {
			capsule.cleanup()
		}
	}()
	profile := filepath.Join(capsule.root, "profile")
	if err := os.Mkdir(profile, 0700); err != nil {
		return nil, err
	}
	cmd, err := localsandbox.Command(capsule.executable, nil, localsandbox.Spec{
		WorkingDir: capsule.work, WritableRoots: []string{capsule.work}, PrivateDir: profile,
		Terminal: &localsandbox.TerminalSize{Rows: size.Rows, Cols: size.Cols},
	})
	if err != nil {
		return nil, err
	}
	childIn, input, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer childIn.Close()
	output, childOut, err := os.Pipe()
	if err != nil {
		_ = input.Close()
		return nil, err
	}
	defer childOut.Close()
	defer func() {
		if !released {
			_ = input.Close()
			_ = output.Close()
		}
	}()
	cmd.Stdin, cmd.Stdout = childIn, childOut
	if callbacks.bindAgent != nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
	fence, err := localsandbox.Attach(cmd)
	if err != nil {
		return nil, err
	}
	defer func() {
		if !released {
			_ = fence.Close()
		}
	}()
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	_ = childIn.Close()
	_ = childOut.Close()
	var namespaceReady bool
	defer func() {
		if released {
			return
		}
		if namespaceReady {
			_ = fence.Stop()
			drainCtx, stop := context.WithTimeout(context.Background(), 2*time.Second)
			retainCapsule = fence.Drained(drainCtx) != nil
			stop()
		}
		_ = fence.Close()
		_ = cmd.Process.Kill()
		waited := make(chan struct{})
		go func() { _ = cmd.Wait(); close(waited) }()
		select {
		case <-waited:
		case <-time.After(2 * time.Second):
			retainCapsule = true
		}
	}()
	readyCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ready, err := fence.Ready(readyCtx)
	if err != nil {
		return nil, err
	}
	namespaceReady = true
	identity, err := identify(ready.PID)
	if err != nil {
		return nil, err
	}
	lease := domain.TerminalLease{Worker: domain.NativeWorkerIdentity{
		PID: ready.PID, BootID: identity.BootID, StartedAt: identity.StartedAt,
		PIDNamespace: strconv.FormatUint(ready.PIDNamespace, 10), NetworkNamespace: strconv.FormatUint(ready.NetworkNamespace, 10),
		LandlockABI: ready.LandlockABI,
	}}
	if err := callbacks.bind(cmd.Process.Pid, lease); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := fence.Permit(); err != nil {
		return nil, err
	}
	released = true
	terminal := &linuxTerminal{input: input, output: output, cmd: cmd, fence: fence, done: make(chan struct{}),
		stopping: make(chan struct{}), acks: make(chan localsandbox.TerminalEvent, 1)}
	go terminal.run(ctx, capsule, callbacks.TerminalCallbacks)
	return terminal, nil
}

type linuxTerminal struct {
	input, output *os.File
	cmd           *exec.Cmd
	fence         *localsandbox.Attestation
	control       sync.Mutex
	sequence      uint64
	stop          sync.Once
	stopping      chan struct{}
	done          chan struct{}
	acks          chan localsandbox.TerminalEvent
	exit          domain.TerminalExit
}

func (t *linuxTerminal) Input(ctx context.Context, data []byte) error {
	return t.send(ctx, localsandbox.TerminalCommand{Kind: "input", Data: data})
}

func (t *linuxTerminal) Resize(ctx context.Context, size domain.TerminalSize) error {
	return t.send(ctx, localsandbox.TerminalCommand{Kind: "resize", Size: localsandbox.TerminalSize{Rows: size.Rows, Cols: size.Cols}})
}

func (t *linuxTerminal) Cancel(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var err error
	t.stop.Do(func() {
		close(t.stopping)
		err = t.send(ctx, localsandbox.TerminalCommand{Kind: "cancel"})
	})
	return err
}

func (t *linuxTerminal) Wait() domain.TerminalExit {
	<-t.done
	return t.exit
}

func (t *linuxTerminal) send(ctx context.Context, command localsandbox.TerminalCommand) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	t.control.Lock()
	defer t.control.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-t.done:
		return domain.PreconditionFailed
	default:
	}
	t.sequence++
	command.Sequence = t.sequence
	deadline, _ := ctx.Deadline()
	if err := t.input.SetWriteDeadline(deadline); err != nil {
		return err
	}
	if err := json.NewEncoder(t.input).Encode(command); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.done:
			select {
			case ack := <-t.acks:
				if ack.Sequence == command.Sequence && !ack.Failed {
					return nil
				}
			default:
			}
			return domain.PreconditionFailed
		case ack := <-t.acks:
			if ack.Sequence == command.Sequence {
				if ack.Failed {
					return domain.Unavailable
				}
				return nil
			}
		}
	}
}

func (t *linuxTerminal) receive(callbacks domain.TerminalCallbacks) domain.TerminalExit {
	defer callbacks.Disconnected()
	var exit domain.TerminalExit
	var outputComplete bool
	frames := localsandbox.TerminalFrames(t.output)
	for frames.Scan() {
		var frame localsandbox.TerminalEvent
		if localsandbox.DecodeTerminalFrame(frames.Bytes(), &frame) != nil {
			return domain.TerminalExit{}
		}
		switch frame.Kind {
		case "output":
			if len(frame.Data) == 0 || len(frame.Data) > 4096 {
				return domain.TerminalExit{}
			}
			callbacks.Output(frame.Data)
		case "ack":
			select {
			case t.acks <- frame:
			default:
				select {
				case <-t.acks:
				default:
				}
				select {
				case t.acks <- frame:
				default:
				}
			}
		case "stream_closed":
			outputComplete = !frame.Failed
			callbacks.Disconnected()
		case "exit":
			if frame.Signal <= 0 && (frame.Code == nil || *frame.Code < 0) || frame.Signal > 0 && frame.Code != nil {
				return domain.TerminalExit{}
			}
			exit = domain.TerminalExit{Code: frame.Code, Signal: frame.Signal, Cancelled: frame.Cancelled}
		default:
			return domain.TerminalExit{}
		}
	}
	exit.OutputComplete = outputComplete && frames.Err() == nil
	return exit
}

func (t *linuxTerminal) run(ctx context.Context, capsule offlineCapsule, callbacks domain.TerminalCallbacks) {
	defer close(t.done)
	defer t.input.Close()
	defer t.output.Close()
	defer t.fence.Close()
	waited := make(chan error, 1)
	go func() { waited <- t.cmd.Wait() }()
	result := make(chan domain.TerminalExit, 1)
	go func() { result <- t.receive(callbacks) }()
	go func() {
		select {
		case <-ctx.Done():
			_ = t.Cancel(context.Background())
		case <-t.done:
		}
	}()
	stop := t.stopping
	var force, abort <-chan time.Time
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		select {
		case err := <-waited:
			drainCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			drainErr := t.fence.Drained(drainCtx)
			cancel()
			if drainErr != nil {
				return
			}
			if err == nil {
				select {
				case t.exit = <-result:
				case <-time.After(time.Second):
				}
			}
			t.exit.Drained = true
			capsule.cleanup()
			return
		case <-stop:
			stop = nil
			timer = time.NewTimer(3 * time.Second)
			force = timer.C
		case <-force:
			force = nil
			_ = t.fence.Stop()
			timer.Reset(2 * time.Second)
			abort = timer.C
		case <-abort:
			_ = t.cmd.Process.Kill()
			return
		}
	}
}
