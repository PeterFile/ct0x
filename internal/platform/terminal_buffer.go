package platform

import (
	"context"
	"crypto/sha256"
	"sync"

	"agentworkspace/internal/domain"
)

const (
	terminalBufferSize = 64 * 1024
	terminalChunkSize  = 4 * 1024
)

type terminalRuntime struct {
	mu              sync.Mutex
	control         sync.Mutex
	controlState    terminalAuthority
	bufferLost      bool
	notify          chan struct{}
	process         domain.TerminalProcess
	cancelOpening   context.CancelFunc
	wantCancel      bool
	controlsClosed  bool
	lastInput       uint64
	inputGeneration uint64
	inputHash       [sha256.Size]byte
	inputErr        error
	buffer          [terminalBufferSize]byte
	next            uint64
}

func (live *terminalRuntime) signalLocked() {
	close(live.notify)
	live.notify = make(chan struct{})
}

func (live *terminalRuntime) signal() {
	live.mu.Lock()
	defer live.mu.Unlock()
	live.signalLocked()
}

func (live *terminalRuntime) output(data []byte) {
	if len(data) == 0 {
		return
	}
	live.mu.Lock()
	defer live.mu.Unlock()
	live.next += uint64(len(data))
	if len(data) > len(live.buffer) {
		data = data[len(data)-len(live.buffer):]
	}
	start := (live.next - uint64(len(data))) % terminalBufferSize
	sent := copy(live.buffer[start:], data)
	copy(live.buffer[:], data[sent:])
	live.signalLocked()
}

func (live *terminalRuntime) notification() <-chan struct{} {
	live.mu.Lock()
	defer live.mu.Unlock()
	return live.notify
}

func (live *terminalRuntime) frame(after uint64) (domain.TerminalFrame, error) {
	live.mu.Lock()
	defer live.mu.Unlock()
	if live.bufferLost {
		return domain.TerminalFrame{Offset: after, Next: after, Gap: true}, nil
	}
	if after > live.next {
		return domain.TerminalFrame{}, domain.Invalid
	}
	oldest := live.next - min(live.next, terminalBufferSize)
	offset := max(after, oldest)
	next := min(offset+terminalChunkSize, live.next)
	frame := domain.TerminalFrame{Offset: offset, Next: next, Gap: after < oldest, InputSequence: live.lastInput}
	if offset < next {
		frame.Data = make([]byte, next-offset)
		copied := copy(frame.Data, live.buffer[offset%terminalBufferSize:])
		copy(frame.Data[copied:], live.buffer[:])
	}
	return frame, nil
}

func (live *terminalRuntime) getProcess() domain.TerminalProcess {
	live.mu.Lock()
	defer live.mu.Unlock()
	return live.process
}

func (live *terminalRuntime) ownsExecution() bool {
	live.mu.Lock()
	defer live.mu.Unlock()
	return live.cancelOpening != nil || live.process != nil
}

func (live *terminalRuntime) closeControls() {
	live.mu.Lock()
	defer live.mu.Unlock()
	live.controlsClosed = true
}

func (live *terminalRuntime) controlProcess() domain.TerminalProcess {
	live.mu.Lock()
	defer live.mu.Unlock()
	if live.controlsClosed {
		return nil
	}
	return live.process
}

func (live *terminalRuntime) cancel(ctx context.Context) error {
	live.mu.Lock()
	live.wantCancel = true
	process, opening := live.process, live.cancelOpening
	live.mu.Unlock()
	if process != nil {
		return process.Cancel(ctx)
	}
	if opening != nil {
		opening()
	}
	return nil
}
