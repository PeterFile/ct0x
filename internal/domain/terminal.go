package domain

import (
	"context"
	"time"
)

const TerminalTransport = "pty"

type TerminalState string

const (
	TerminalStarting        TerminalState = "starting"
	TerminalRunning         TerminalState = "running"
	TerminalCancelRequested TerminalState = "cancel_requested"
	TerminalUnknown         TerminalState = "unknown"
	TerminalExited          TerminalState = "exited"
	TerminalFailed          TerminalState = "failed"
	TerminalCancelled       TerminalState = "cancelled"
)

func (state TerminalState) Active() bool {
	switch state {
	case TerminalStarting, TerminalRunning, TerminalCancelRequested, TerminalUnknown:
		return true
	default:
		return false
	}
}

type TerminalRun struct {
	ID ID `json:"id"`
	Scope
	ProviderID string        `json:"provider_id"`
	State      TerminalState `json:"state"`
	Code       *int          `json:"exit_code,omitempty"`
	Signal     int           `json:"signal,omitempty"`
	Reason     string        `json:"reason,omitempty"`
	Lease      TerminalLease `json:"-"`
	CreatedAt  time.Time     `json:"created_at"`
	UpdatedAt  time.Time     `json:"updated_at"`
}

type TerminalLease struct {
	Process ProcessIdentity
	Worker  NativeWorkerIdentity
}

func (lease TerminalLease) Bound() bool {
	return lease.Process.PID > 1 || lease.Worker.PID > 1
}

type TerminalSize struct {
	Rows uint16 `json:"rows"`
	Cols uint16 `json:"cols"`
}

func (size TerminalSize) Valid() bool {
	return size.Rows > 0 && size.Rows <= 512 && size.Cols > 0 && size.Cols <= 512
}

type TerminalStart struct {
	ProviderID string `json:"provider_id"`
	TerminalSize
}

type TerminalInput struct {
	Sequence uint64 `json:"sequence"`
	Data     []byte `json:"data"`
}

type TerminalProof struct {
	WindowID   string `json:"window_id"`
	StreamID   string `json:"stream_id"`
	Generation uint64 `json:"generation"`
}

type TerminalControl struct {
	StreamID   string     `json:"stream_id"`
	Generation uint64     `json:"generation"`
	Controlled bool       `json:"controlled"`
	CanControl bool       `json:"can_control"`
	Mine       bool       `json:"mine"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
}

type TerminalStream func(after uint64) (TerminalFrame, <-chan struct{}, error)

type TerminalFrame struct {
	Control       *TerminalControl `json:"control,omitempty"`
	Run           TerminalRun      `json:"run"`
	Offset        uint64           `json:"offset"`
	Next          uint64           `json:"next"`
	Gap           bool             `json:"gap,omitempty"`
	Data          []byte           `json:"data,omitempty"`
	InputSequence uint64           `json:"input_sequence"`
}

type TerminalExit struct {
	Drained        bool
	Cancelled      bool
	OutputComplete bool
	Code           *int
	Signal         int
	Reason         string
}

type TerminalCallbacks struct {
	Bind         func(TerminalLease) error
	Output       func([]byte)
	Disconnected func()
}

type TerminalProcess interface {
	Input(context.Context, []byte) error
	Resize(context.Context, TerminalSize) error
	Cancel(context.Context) error
	Wait() TerminalExit
}

type TerminalDriver interface {
	OpenTerminal(context.Context, TerminalStart, TerminalCallbacks) (TerminalProcess, error)
	InspectTerminal(context.Context, string, TerminalLease) (ProcessState, error)
}

type TerminalService interface {
	Terminals(context.Context, Scope) ([]TerminalRun, error)
	PrepareTerminal(context.Context, Scope, string) (TerminalControl, error)
	OpenTerminalStream(context.Context, Scope, ID, string) (TerminalStream, error)
	ControlTerminal(context.Context, Scope, ID, string, TerminalProof) (TerminalControl, error)
	RemoteTerminalControl() bool
	SetRemoteTerminalControl(bool)
	RevokeTerminalDevice(string)
	StartTerminal(context.Context, Scope, TerminalStart, TerminalProof, Mutation) (TerminalRun, error)
	TerminalFrame(context.Context, Scope, ID, uint64) (TerminalFrame, <-chan struct{}, error)
	TerminalInput(context.Context, Scope, ID, TerminalInput, TerminalProof) error
	ResizeTerminal(context.Context, Scope, ID, TerminalSize, TerminalProof) error
	CancelTerminal(context.Context, Scope, ID, TerminalProof, Mutation) (TerminalRun, error)
	ReconcileTerminal(context.Context, Scope, ID, TerminalProof, Mutation) (TerminalRun, error)
}
