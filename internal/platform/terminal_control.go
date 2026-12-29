package platform

import (
	"context"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/remote"
)

const terminalControlDuration = 30 * time.Second

type terminalWindow struct {
	device string
	id     string
}

type terminalPermit struct {
	scope   domain.Scope
	id      string
	expires time.Time
}

type terminalViewer struct {
	window terminalWindow
	stream string
	ctx    context.Context
}

type terminalAuthority struct {
	viewers    map[terminalWindow]*terminalViewer
	generation uint64
	owner      *terminalViewer
	expires    time.Time
	timer      *time.Timer
}

func (s *Service) RemoteTerminalControl() bool {
	return s.remoteTerminals.Load()
}

func (s *Service) SetRemoteTerminalControl(enabled bool) {
	s.terminalMu.Lock()
	defer s.terminalMu.Unlock()
	if s.remoteTerminals.Swap(enabled) == enabled {
		return
	}
	if !enabled {
		s.revokeTerminalDeviceLocked("")
	} else {
		for _, live := range s.terminals {
			live.signal()
		}
	}
	s.events.Publish(domain.Event{Type: terminalEvent, At: now()})
}

func (s *Service) RevokeTerminalDevice(device string) {
	if device == "" {
		return
	}
	s.terminalMu.Lock()
	defer s.terminalMu.Unlock()
	s.revokeTerminalDeviceLocked(device)
}

func (s *Service) revokeTerminalDeviceLocked(device string) {
	matches := func(window terminalWindow) bool {
		return window.device != "" && (device == "" || device == window.device)
	}
	for window := range s.terminalStarts {
		if matches(window) {
			delete(s.terminalStarts, window)
		}
	}
	for _, live := range s.terminals {
		live.control.Lock()
		state := &live.controlState
		for window := range state.viewers {
			if matches(window) {
				delete(state.viewers, window)
			}
		}
		if state.owner != nil && matches(state.owner.window) {
			live.setOwner(nil)
		} else {
			live.signal()
		}
		live.control.Unlock()
	}
}

func (s *Service) terminalEnabled(ctx context.Context) bool {
	return ctx.Err() == nil && (remote.DeviceID(ctx) == "" || remote.WorkspaceAccess(ctx) && s.RemoteTerminalControl())
}

func (s *Service) activeTerminal(ctx context.Context, scope domain.Scope, id domain.ID) (domain.TerminalRun, error) {
	return view(ctx, s, func(r domain.Reader) (domain.TerminalRun, error) {
		if err := requireActiveScope(r, scope); err != nil {
			return domain.TerminalRun{}, err
		}
		return r.Terminal(scope, id)
	})
}

func (s *Service) PrepareTerminal(ctx context.Context, scope domain.Scope, window string) (domain.TerminalControl, error) {
	if window == "" || len(window) > 128 || scope.ProjectID == "" || scope.ChannelID == "" {
		return domain.TerminalControl{}, domain.Invalid
	}
	if !s.terminalEnabled(ctx) {
		return domain.TerminalControl{}, domain.Forbidden
	}
	if err := s.read(ctx, func(r domain.Reader) error { return requireActiveScope(r, scope) }); err != nil {
		return domain.TerminalControl{}, err
	}
	s.terminalMu.Lock()
	defer s.terminalMu.Unlock()
	if !s.terminalEnabled(ctx) {
		return domain.TerminalControl{}, domain.Forbidden
	}
	if s.terminalStarts == nil {
		s.terminalStarts = make(map[terminalWindow]terminalPermit)
	}
	at := time.Now()
	for key, permit := range s.terminalStarts {
		if !at.Before(permit.expires) {
			delete(s.terminalStarts, key)
		}
	}
	key := terminalWindow{device: remote.DeviceID(ctx), id: window}
	if _, ok := s.terminalStarts[key]; !ok && len(s.terminalStarts) >= 128 {
		return domain.TerminalControl{}, domain.Unavailable
	}
	permit := terminalPermit{scope: scope, id: string(newID()), expires: at.Add(terminalControlDuration)}
	s.terminalStarts[key] = permit
	expires := permit.expires.UTC()
	return domain.TerminalControl{StreamID: permit.id, Generation: 1, CanControl: true, ExpiresAt: &expires}, nil
}

func (live *terminalRuntime) setOwner(viewer *terminalViewer) {
	state := &live.controlState
	state.generation = state.generation%((1<<53)-1) + 1
	state.owner = viewer
	if viewer != nil {
		live.renewOwner()
		return
	}
	if state.timer != nil {
		state.timer.Stop()
		state.timer = nil
	}
	live.signal()
}

func (live *terminalRuntime) renewOwner() {
	state := &live.controlState
	state.expires = time.Now().Add(terminalControlDuration)
	if state.timer == nil {
		state.timer = time.AfterFunc(terminalControlDuration, func() {
			live.control.Lock()
			defer live.control.Unlock()
			live.expireOwner()
		})
	} else {
		state.timer.Reset(terminalControlDuration)
	}
	live.signal()
}

func (live *terminalRuntime) expireOwner() {
	state := &live.controlState
	if owner := state.owner; owner != nil && (!time.Now().Before(state.expires) || owner.ctx != nil && owner.ctx.Err() != nil) {
		live.setOwner(nil)
	}
}

func (live *terminalRuntime) closeViewer(viewer *terminalViewer) {
	live.control.Lock()
	defer live.control.Unlock()
	state := &live.controlState
	if state.viewers[viewer.window] == viewer {
		delete(state.viewers, viewer.window)
		if state.owner == viewer {
			live.setOwner(nil)
		}
	}
}

func (s *Service) canControlTerminal(ctx context.Context, run domain.TerminalRun) bool {
	if !run.State.Active() || !s.terminalEnabled(ctx) {
		return false
	}
	return remote.DeviceID(ctx) == "" || run.State == domain.TerminalStarting || run.State == domain.TerminalRunning
}

func (s *Service) terminalStatus(live *terminalRuntime, viewer *terminalViewer, run domain.TerminalRun) domain.TerminalControl {
	state := &live.controlState
	live.expireOwner()
	if state.owner != nil && !run.State.Active() {
		live.setOwner(nil)
	}
	out := domain.TerminalControl{StreamID: viewer.stream, Generation: state.generation, CanControl: s.canControlTerminal(viewer.ctx, run), Controlled: state.owner != nil}
	if state.owner != nil {
		until := state.expires.UTC()
		out.ExpiresAt = &until
		out.Mine = state.owner == viewer && out.CanControl
	}
	return out
}

func (s *Service) OpenTerminalStream(ctx context.Context, scope domain.Scope, id domain.ID, window string) (domain.TerminalStream, error) {
	if window == "" || len(window) > 128 {
		return nil, domain.Invalid
	}
	run, err := s.terminal(ctx, scope, id)
	if err != nil {
		return nil, err
	}
	read := func(after uint64) (domain.TerminalFrame, <-chan struct{}, error) {
		return s.TerminalFrame(ctx, scope, id, after)
	}
	if !run.State.Active() {
		return read, nil
	}

	s.terminalMu.Lock()
	live := s.terminals[id]
	if live == nil {
		live = &terminalRuntime{notify: make(chan struct{}), bufferLost: true}
		live.controlState.generation = 1
		s.terminals[id] = live
	}
	s.terminalMu.Unlock()
	live.control.Lock()
	defer live.control.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key := terminalWindow{device: remote.DeviceID(ctx), id: window}
	viewer := &terminalViewer{window: key, stream: string(newID()), ctx: ctx}
	state := &live.controlState
	if state.viewers == nil {
		state.viewers = make(map[terminalWindow]*terminalViewer)
	}
	state.viewers[key] = viewer
	live.expireOwner()
	if owner := state.owner; owner != nil && owner.window == key {
		if owner.stream == "" && s.canControlTerminal(ctx, run) {
			state.owner = viewer
		} else {
			live.setOwner(nil)
		}
	}
	context.AfterFunc(ctx, func() { live.closeViewer(viewer) })
	return func(after uint64) (domain.TerminalFrame, <-chan struct{}, error) {
		frame, notify, err := read(after)
		if err != nil {
			return domain.TerminalFrame{}, nil, err
		}
		live.control.Lock()
		defer live.control.Unlock()
		if state.viewers[key] != viewer || ctx.Err() != nil {
			return domain.TerminalFrame{}, nil, domain.Forbidden
		}
		control := s.terminalStatus(live, viewer, frame.Run)
		frame.Control = &control
		live.mu.Lock()
		frame.InputSequence = live.lastInput
		live.mu.Unlock()
		return frame, notify, nil
	}, nil
}

func (s *Service) terminalViewer(ctx context.Context, live *terminalRuntime, run domain.TerminalRun, proof domain.TerminalProof) (*terminalViewer, error) {
	state := &live.controlState
	live.expireOwner()
	if !run.State.Active() || state.generation != proof.Generation {
		return nil, domain.PreconditionFailed
	}
	viewer := state.viewers[terminalWindow{device: remote.DeviceID(ctx), id: proof.WindowID}]
	if !s.canControlTerminal(ctx, run) || viewer == nil || viewer.ctx.Err() != nil || viewer.stream != proof.StreamID {
		return nil, domain.Forbidden
	}
	return viewer, nil
}

func (s *Service) checkOwner(ctx context.Context, live *terminalRuntime, run domain.TerminalRun, proof domain.TerminalProof) error {
	viewer, err := s.terminalViewer(ctx, live, run, proof)
	if err != nil {
		return err
	}
	if viewer != live.controlState.owner {
		return domain.Forbidden
	}
	return nil
}

func (s *Service) ControlTerminal(ctx context.Context, scope domain.Scope, id domain.ID, action string, proof domain.TerminalProof) (domain.TerminalControl, error) {
	live := s.terminalLive(id)
	if live == nil {
		return domain.TerminalControl{}, domain.PreconditionFailed
	}
	live.control.Lock()
	defer live.control.Unlock()
	run, err := s.activeTerminal(ctx, scope, id)
	if err != nil {
		return domain.TerminalControl{}, err
	}
	viewer, err := s.terminalViewer(ctx, live, run, proof)
	if err != nil {
		return domain.TerminalControl{}, err
	}
	switch action {
	case "take":
		live.setOwner(viewer)
	case "renew", "release":
		if live.controlState.owner != viewer {
			return domain.TerminalControl{}, domain.Forbidden
		}
		if action == "renew" {
			live.renewOwner()
		} else {
			live.setOwner(nil)
		}
	case "revoke":
		if remote.DeviceID(ctx) != "" {
			return domain.TerminalControl{}, domain.Forbidden
		}
		live.setOwner(nil)
	default:
		return domain.TerminalControl{}, domain.Invalid
	}
	return s.terminalStatus(live, viewer, run), nil
}
