package platform_test

import (
	"context"
	"errors"
	"strconv"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

func controlledTerminal(t *testing.T) (*platform.Service, domain.Scope, domain.ID, *testTerminalHandle) {
	t.Helper()
	handle := newTestTerminalHandle()
	p := &terminalFixtureProvider{testProvider: &testProvider{runs: make(chan domain.RunRequest, 8)}}
	p.open = func(ctx context.Context, _ domain.TerminalStart, callbacks domain.TerminalCallbacks) (domain.TerminalProcess, error) {
		handle.ctx = ctx
		if err := callbacks.Bind(fixtureTerminalLease); err != nil {
			return nil, err
		}
		return handle, nil
	}
	s, _, scope := startTerminalService(t, 2, p)
	if s.RemoteTerminalControl() {
		t.Fatal("remote control enabled at startup")
	}
	if _, err := s.StartTerminal(t.Context(), scope, terminalStartRequest(), domain.TerminalProof{}, key("no grant")); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("start without a grant: %v", err)
	}
	permit := prepareTerminal(t, s, scope, "main")
	bad := permit
	bad.WindowID = "other"
	if _, err := s.StartTerminal(t.Context(), scope, terminalStartRequest(), bad, key("bad grant")); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("start from another window: %v", err)
	}
	run, err := s.StartTerminal(t.Context(), scope, terminalStartRequest(), permit, key("granted"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.StartTerminal(t.Context(), scope, terminalStartRequest(), permit, key("consumed")); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("reused launch grant: %v", err)
	}
	waitTerminalState(t, s, scope, run.ID, domain.TerminalRunning)
	return s, scope, run.ID, handle
}

func terminalStatus(t *testing.T, stream domain.TerminalStream) domain.TerminalControl {
	t.Helper()
	f, _, err := stream(0)
	if err != nil || f.Control == nil {
		t.Fatalf("control snapshot: %v", err)
	}
	return *f.Control
}

func TestTerminalWindowControl(t *testing.T) {
	s, scope, id, handle := controlledTerminal(t)
	ctx := t.Context()
	first, disconnect := context.WithCancel(ctx)
	defer disconnect()
	other, b := watchTerminal(t, ctx, s, scope, id, "other")
	if c := terminalStatus(t, other); !c.Controlled || c.Mine {
		t.Fatalf("unrelated window gained launch grant")
	}
	main, a := watchTerminal(t, first, s, scope, id, "main")
	if c := terminalStatus(t, main); !c.Mine || c.ExpiresAt == nil || a.StreamID == b.StreamID {
		t.Fatal("incorrect initial owner")
	}
	input := domain.TerminalInput{Sequence: 1, Data: []byte("first")}
	size := domain.TerminalSize{Rows: 42, Cols: 130}
	if err := s.TerminalInput(ctx, scope, id, input, b); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("observer input: %v", err)
	}
	if err := s.ResizeTerminal(ctx, scope, id, size, b); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("observer resize: %v", err)
	}
	if _, err := s.CancelTerminal(ctx, scope, id, b, key("observer cancel")); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("observer cancel: %v", err)
	}
	if _, err := s.ControlTerminal(ctx, scope, id, "renew", b); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("observer renewal: %v", err)
	}
	if err := s.TerminalInput(ctx, scope, id, input, a); err != nil {
		t.Fatal(err)
	}
	if string(terminalReceive(t, handle.inputs)) != "first" {
		t.Fatal("initial owner input lost")
	}
	_, notify, err := main(0)
	if err != nil {
		t.Fatal(err)
	}
	taken, err := s.ControlTerminal(ctx, scope, id, "take", b)
	if err != nil || !taken.Mine || taken.Generation <= a.Generation {
		t.Fatalf("take: %v", err)
	}
	select {
	case <-notify:
	default:
		t.Fatal("ownership changed without notification")
	}
	if _, err := s.ControlTerminal(ctx, scope, id, "take", a); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("late concurrent takeover: %v", err)
	}
	b.Generation = taken.Generation
	snapshot, _, err := other(0)
	if err != nil || snapshot.Control == nil || !snapshot.Control.Mine || snapshot.Control.Generation != b.Generation || snapshot.InputSequence != input.Sequence {
		t.Fatalf("takeover frame did not include the last input sequence: %v", err)
	}
	if c := terminalStatus(t, main); c.Mine || !c.Controlled || c.Generation != b.Generation {
		t.Fatal("old window still controls terminal")
	}
	if err := s.TerminalInput(ctx, scope, id, input, a); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("old proof reused accepted sequence: %v", err)
	}
	if err := s.TerminalInput(ctx, scope, id, input, b); !errors.Is(err, domain.Conflict) {
		t.Fatalf("new owner reused old input sequence: %v", err)
	}
	input = domain.TerminalInput{Sequence: 2, Data: []byte("second")}
	if err := s.TerminalInput(ctx, scope, id, input, a); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("delayed input: %v", err)
	}
	if err := s.ResizeTerminal(ctx, scope, id, size, a); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("delayed resize: %v", err)
	}
	if _, err := s.CancelTerminal(ctx, scope, id, a, key("delayed cancel")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("delayed cancel: %v", err)
	}
	if len(handle.inputs)+len(handle.sizes)+len(handle.cancels) != 0 {
		t.Fatal("observer changed process")
	}
	disconnect()
	if err := s.ResizeTerminal(ctx, scope, id, size, b); err != nil || terminalReceive(t, handle.sizes) != size {
		t.Fatalf("owner resize after old connection closure: %v", err)
	}
	if err := s.TerminalInput(ctx, scope, id, input, b); err != nil || string(terminalReceive(t, handle.inputs)) != "second" {
		t.Fatalf("owner input: %v", err)
	}
	replacement, proof := watchTerminal(t, ctx, s, scope, id, "main")
	revoked, err := s.ControlTerminal(ctx, scope, id, "revoke", proof)
	if err != nil || revoked.Controlled || revoked.Generation <= b.Generation || terminalStatus(t, other).Mine {
		t.Fatalf("host revoke: %v", err)
	}
	if err := s.ResizeTerminal(ctx, scope, id, size, b); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("old owner resized after revoke: %v", err)
	}
	proof.Generation = terminalStatus(t, replacement).Generation
	again, err := s.ControlTerminal(ctx, scope, id, "take", proof)
	if err != nil || !again.Mine {
		t.Fatalf("take after revoke: %v", err)
	}
	proof.Generation = again.Generation
	released, err := s.ControlTerminal(ctx, scope, id, "release", proof)
	if err != nil || released.Controlled || released.Generation <= proof.Generation {
		t.Fatalf("release: %v", err)
	}
	handle.result <- domain.TerminalExit{Drained: true, Code: new(int)}
	waitTerminalState(t, s, scope, id, domain.TerminalExited)
	proof.Generation = released.Generation
	if _, err := s.ControlTerminal(ctx, scope, id, "take", proof); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("acquired completed terminal: %v", err)
	}
}

func TestTerminalControlExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, scope, id, handle := controlledTerminal(t)
		ctx := t.Context()
		first, disconnect := context.WithCancel(ctx)
		stream, proof := watchTerminal(t, first, s, scope, id, "main")
		expires := terminalStatus(t, stream).ExpiresAt
		stale := prepareTerminal(t, s, scope, "stale")
		time.Sleep(20 * time.Second)
		renewal, err := s.ControlTerminal(ctx, scope, id, "renew", proof)
		if err != nil || renewal.Generation != proof.Generation || renewal.ExpiresAt == nil || expires == nil || !renewal.ExpiresAt.After(*expires) {
			t.Fatalf("invalid renewal: %v", err)
		}
		time.Sleep(12 * time.Second)
		if !terminalStatus(t, stream).Mine {
			t.Fatal("renewed control expired early")
		}
		if _, err := s.StartTerminal(ctx, scope, terminalStartRequest(), stale, key("expired")); !errors.Is(err, domain.Forbidden) {
			t.Fatalf("expired launch grant: %v", err)
		}
		_, notify, err := stream(0)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Second)
		synctest.Wait()
		select {
		case <-notify:
		default:
			t.Fatal("expired control did not wake observers")
		}
		if _, err := s.ControlTerminal(ctx, scope, id, "renew", proof); !errors.Is(err, domain.PreconditionFailed) {
			t.Fatalf("renewed expired control: %v", err)
		}
		expired := terminalStatus(t, stream)
		if expired.Controlled || expired.Mine || expired.Generation <= proof.Generation {
			t.Fatal("expired controller still held control")
		}
		proof.Generation = expired.Generation
		grant, err := s.ControlTerminal(ctx, scope, id, "take", proof)
		if err != nil || !grant.Mine {
			t.Fatalf("reacquire after expiry: %v", err)
		}
		proof.Generation = grant.Generation
		disconnect()
		if err := s.TerminalInput(ctx, scope, id, domain.TerminalInput{Sequence: 1, Data: []byte("late")}, proof); err == nil || len(handle.inputs) != 0 {
			t.Fatal("disconnected owner could write")
		}
		fresh, next := watchTerminal(t, ctx, s, scope, id, "main")
		if terminalStatus(t, fresh).Mine || next.StreamID == proof.StreamID {
			t.Fatal("reconnect restored control")
		}
		if _, err := s.ControlTerminal(ctx, scope, id, "take", next); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if !terminalStatus(t, fresh).Mine {
			t.Fatal("old connection cleanup revoked new control")
		}
	})
}

func TestTerminalControlSurvivesCompletedBufferEviction(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		handle := newTestTerminalHandle()
		var attempted atomic.Bool
		p := &terminalFixtureProvider{testProvider: &testProvider{runs: make(chan domain.RunRequest, 8)}}
		p.open = func(ctx context.Context, _ domain.TerminalStart, callbacks domain.TerminalCallbacks) (domain.TerminalProcess, error) {
			if attempted.Swap(true) {
				return nil, domain.Unavailable
			}
			handle.ctx = ctx
			if err := callbacks.Bind(fixtureTerminalLease); err != nil {
				return nil, err
			}
			callbacks.Output([]byte("retained"))
			return handle, nil
		}
		s, _, scope := startTerminalService(t, 2, p)
		run, err := s.StartTerminal(ctx, scope, terminalStartRequest(), prepareTerminal(t, s, scope, "main"), key("unknown"))
		if err != nil {
			t.Fatal(err)
		}
		waitTerminalState(t, s, scope, run.ID, domain.TerminalRunning)
		main, proof := watchTerminal(t, ctx, s, scope, run.ID, "main")
		handle.result <- domain.TerminalExit{}
		waitTerminalState(t, s, scope, run.ID, domain.TerminalUnknown)
		synctest.Wait()
		channel, err := s.CreateChannel(ctx, scope.ProjectID, domain.ChannelInput{Name: "新窗口"}, key("other channel"))
		if err != nil {
			t.Fatal(err)
		}
		other := domain.Scope{ProjectID: scope.ProjectID, ChannelID: channel.ID}
		for i := 0; i < 33; i++ {
			w := strconv.Itoa(i)
			another, err := s.StartTerminal(ctx, other, terminalStartRequest(), prepareTerminal(t, s, other, w), key("other"+w))
			if err != nil {
				t.Fatal(err)
			}
			waitTerminalState(t, s, other, another.ID, domain.TerminalFailed)
		}
		synctest.Wait()
		viewer, _ := watchTerminal(t, ctx, s, scope, run.ID, "observer")
		if !terminalStatus(t, viewer).Controlled || !terminalStatus(t, main).Mine {
			t.Fatal("unsettled terminal lost its controller")
		}
		frame, _, err := viewer(0)
		if err != nil || frame.Gap || string(frame.Data) != "retained" {
			t.Fatal("unsettled output was evicted")
		}
		p.inspect.Store(domain.ProcessAbsent)
		if _, err := s.ReconcileTerminal(ctx, scope, run.ID, proof, key("settle after retention")); err != nil {
			t.Fatal(err)
		}
		if terminalStatus(t, viewer).Controlled {
			t.Fatal("settled terminal retained control")
		}
	})
}
