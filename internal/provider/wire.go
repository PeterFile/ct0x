package provider

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"

	"agentworkspace/internal/domain"
)

type wire struct {
	ctx           context.Context
	input, output *os.File
	incoming      chan json.RawMessage
	done          chan struct{}
	scanErr       error
	identity      domain.ProcessIdentity
	command       *exec.Cmd
	group         sessionGroup
}

var protocolError = domain.Problem{Code: domain.Unavailable, Message: "提供方协议回执不完整或不匹配"}

type protocolEOF struct{}

func (protocolEOF) Error() string { return protocolError.Error() }

func (protocolEOF) Unwrap() []error { return []error{protocolError, io.ErrUnexpectedEOF} }

const maxWireFrame = 16 << 20

type workerGate struct {
	group  func(domain.ProcessIdentity) (sessionGroup, error)
	attach func(*exec.Cmd) (*os.File, *os.File, error)
	pid    func(context.Context, *os.File) (int, error)
}

func startWire(ctx context.Context, cmd *exec.Cmd, bind func(domain.ProviderEvent) error) (*wire, error) {
	return startWorkerWire(ctx, cmd, bind, nil, scanWireFrames)
}

func startWorkerWire(ctx context.Context, cmd *exec.Cmd, bind func(domain.ProviderEvent) error, worker *workerGate, scan func(*wire) error) (*wire, error) {
	stdin, input, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer stdin.Close()
	output, stdout, err := os.Pipe()
	if err != nil {
		input.Close()
		return nil, err
	}
	defer stdout.Close()
	cmd.Stdin, cmd.Stdout = stdin, stdout
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	var gate, permit *os.File
	if bind != nil || worker != nil {
		attach := prepareLaunchGate
		if worker != nil {
			attach = worker.attach
		}
		gate, permit, err = attach(cmd)
		if err != nil {
			input.Close()
			output.Close()
			return nil, err
		}
		defer permit.Close()
	}
	startErr := cmd.Start()
	if gate != nil {
		gate.Close()
	}
	if startErr != nil {
		input.Close()
		output.Close()
		return nil, startErr
	}
	w := &wire{ctx: ctx, input: input, output: output, incoming: make(chan json.RawMessage, 16), done: make(chan struct{}), command: cmd}
	pid := cmd.Process.Pid
	if worker != nil {
		pid, err = worker.pid(ctx, permit)
	}
	if err == nil && pid > 1 {
		w.identity, err = identify(pid)
	}
	if err != nil || pid <= 1 || w.identity.PID != pid || w.identity.PGID != pid || w.identity.BootID == "" || w.identity.StartedAt == "" {
		if permit != nil {
			permit.Close()
		}
		cmd.Process.Kill()
		cmd.Wait()
		input.Close()
		output.Close()
		if bind != nil || worker != nil {
			return nil, protocolError
		}
		return w, protocolError
	}
	if permit != nil {
		if worker != nil && worker.group != nil {
			w.group, err = worker.group(w.identity)
		}
		if err == nil && bind != nil {
			err = bind(domain.ProviderEvent{Process: &w.identity})
		}
		if err == nil {
			err = ctx.Err()
		}
		if err == nil {
			_, err = permit.Write([]byte{1})
		}
		if err != nil {
			permit.Close()
			if worker != nil {
				if _, absent, _ := w.finish(nil); !absent {
					_ = cmd.Process.Kill()
					return w, err
				}
				return nil, err
			}
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			input.Close()
			output.Close()
			return nil, err
		}
	}
	go func() {
		defer close(w.incoming)
		w.scanErr = scan(w)
	}()
	return w, nil
}

func scanWireFrames(w *wire) error {
	scan := bufio.NewScanner(w.output)
	scan.Buffer(make([]byte, 64<<10), maxWireFrame)
	for scan.Scan() {
		if !w.enqueue(scan.Bytes()) {
			return nil
		}
	}
	return scan.Err()
}

func (w *wire) enqueue(frame []byte) bool {
	select {
	case w.incoming <- append(json.RawMessage(nil), frame...):
		return true
	case <-w.done:
		return false
	}
}

func (w *wire) incomingError() error {
	if w.scanErr != nil {
		return protocolError
	}
	return io.ErrUnexpectedEOF
}

func (w *wire) send(value any) error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	deadline := time.Now().Add(5 * time.Second)
	if end, ok := w.ctx.Deadline(); ok && end.Before(deadline) {
		deadline = end
	}
	if err := w.input.SetWriteDeadline(deadline); err != nil {
		return err
	}
	return json.NewEncoder(w.input).Encode(value)
}

func (w *wire) read(value any) error {
	raw, err := w.next(nil)
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, value); err != nil {
		return protocolError
	}
	return nil
}

func (w *wire) next(cancel <-chan struct{}) (json.RawMessage, error) {
	if err := w.ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case <-w.ctx.Done():
		return nil, w.ctx.Err()
	case <-cancel:
		return nil, errAdapterCancelRequested
	case raw, ok := <-w.incoming:
		if !ok {
			if w.scanErr != nil {
				return nil, protocolError
			}
			return nil, io.EOF
		}
		return raw, nil
	}
}

func (w *wire) close() bool {
	exit, absent, _ := w.finish(nil)
	return exit == 0 && absent
}

func (w *wire) killGroup() {
	if w.group != nil {
		w.group.kill()
		return
	}
	want := w.identity
	if live, err := identify(want.PID); err == nil && live == want {
		_ = syscall.Kill(-want.PGID, syscall.SIGKILL)
	}
}

func (w *wire) finish(onFrame func(json.RawMessage) error) (exit int, absent bool, frameErr error) {
	if w.group != nil {
		defer func() {
			if w.group.close() {
				w.group = nil
			} else {
				absent = false
			}
		}()
	}
	w.input.Close()
	result := make(chan error, 1)
	go func() { result <- w.command.Wait() }()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	exit = -1
	frames, wait := w.incoming, result
drain:
	for wait != nil || (onFrame != nil && frames != nil) {
		select {
		case raw, ok := <-frames:
			if !ok {
				frames = nil
				if onFrame != nil && frameErr == nil && w.scanErr != nil {
					frameErr = protocolError
				}
			} else if onFrame != nil && frameErr == nil {
				frameErr = onFrame(raw)
			}
		case err := <-wait:
			wait = nil
			if err == nil {
				exit = 0
			} else if failure, ok := err.(*exec.ExitError); ok {
				exit = failure.ExitCode()
			}
		case <-timer.C:
			exit = -1
			if wait != nil {
				w.killGroup()
				select {
				case <-wait:
					wait = nil
				case <-time.After(time.Second):
				}
			}
			break drain
		}
	}
	close(w.done)
	w.output.Close()
	if wait == nil {
		deadline := time.Now().Add(time.Second)
		for {
			err := syscall.Kill(-w.identity.PGID, 0)
			if errors.Is(err, syscall.ESRCH) {
				return exit, true, frameErr
			}
			if err != nil || time.Now().After(deadline) {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	return exit, false, frameErr
}
