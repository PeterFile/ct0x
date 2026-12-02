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
	result        chan error
	identity      domain.ProcessIdentity
	command       *exec.Cmd
}

var protocolError = domain.Problem{Code: domain.Unavailable, Message: "提供方协议回执不完整或不匹配"}

func startWire(ctx context.Context, cmd *exec.Cmd) (*wire, error) {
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
	if err := cmd.Start(); err != nil {
		input.Close()
		output.Close()
		return nil, err
	}
	w := &wire{ctx: ctx, input: input, output: output, incoming: make(chan json.RawMessage, 16), done: make(chan struct{}), result: make(chan error, 1), command: cmd}
	w.identity, err = identify(cmd.Process.Pid)
	if err != nil || w.identity.PGID != cmd.Process.Pid || w.identity.BootID == "" || w.identity.StartedAt == "" {
		cmd.Process.Kill()
		cmd.Wait()
		input.Close()
		output.Close()
		return w, protocolError
	}
	go func() {
		defer close(w.incoming)
		scan := bufio.NewScanner(output)
		scan.Buffer(make([]byte, 64<<10), 16<<20)
		for scan.Scan() {
			frame := append(json.RawMessage(nil), scan.Bytes()...)
			select {
			case w.incoming <- frame:
			case <-w.done:
				return
			}
		}
	}()
	return w, nil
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
	select {
	case <-w.ctx.Done():
		return w.ctx.Err()
	case raw, ok := <-w.incoming:
		if !ok {
			return io.ErrUnexpectedEOF
		}
		if err := json.Unmarshal(raw, value); err != nil {
			return protocolError
		}
		return nil
	}
}

func (w *wire) close() bool {
	w.input.Close()
	go func() {
		for range w.incoming {
		}
	}()
	go func() { w.result <- w.command.Wait() }()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	clean := false
	select {
	case err := <-w.result:
		clean = err == nil
	case <-timer.C:
		live, err := identify(w.identity.PID)
		if err == nil && live == w.identity {
			_ = syscall.Kill(-w.identity.PGID, syscall.SIGKILL)
		}
		select {
		case <-w.result:
		case <-time.After(time.Second):
		}
	}
	close(w.done)
	w.output.Close()
	return clean && errors.Is(syscall.Kill(-w.identity.PGID, 0), syscall.ESRCH)
}
