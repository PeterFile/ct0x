package platform_test

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

const terminalProviderID = "terminal-only"

var fixtureTerminalLease = domain.TerminalLease{Process: domain.ProcessIdentity{
	PID: 511, PGID: 511, StartedAt: "start", BootID: "boot",
}}

type terminalFixtureProvider struct {
	*testProvider
	open    func(context.Context, domain.TerminalStart, domain.TerminalCallbacks) (domain.TerminalProcess, error)
	inspect atomic.Value
}

func (p *terminalFixtureProvider) Probe(ctx context.Context) ([]domain.ProviderStatus, error) {
	others, err := p.testProvider.Probe(ctx)
	return append(others, domain.ProviderStatus{
		DriverSpec: domain.DriverSpec{ID: terminalProviderID, Transport: "custom", Capabilities: domain.DriverCapabilities{Terminal: true}},
		Path:       "/terminal",
		Version:    "1",
		Install:    domain.InstallPresent,
		Account:    domain.AccountNotRequired,
	}), err
}

func (p *terminalFixtureProvider) OpenTerminal(ctx context.Context, start domain.TerminalStart, callbacks domain.TerminalCallbacks) (domain.TerminalProcess, error) {
	return p.open(ctx, start, callbacks)
}

func (p *terminalFixtureProvider) InspectTerminal(_ context.Context, providerID string, lease domain.TerminalLease) (domain.ProcessState, error) {
	if providerID != terminalProviderID || lease != fixtureTerminalLease {
		return domain.ProcessMismatch, nil
	}
	if value := p.inspect.Load(); value != nil {
		return value.(domain.ProcessState), nil
	}
	return domain.ProcessMatching, nil
}

type testTerminalHandle struct {
	ctx     context.Context
	result  chan domain.TerminalExit
	waited  chan struct{}
	inputs  chan []byte
	sizes   chan domain.TerminalSize
	cancels chan struct{}
}

func newTestTerminalHandle() *testTerminalHandle {
	return &testTerminalHandle{result: make(chan domain.TerminalExit, 1), waited: make(chan struct{}), inputs: make(chan []byte, 4),
		sizes: make(chan domain.TerminalSize, 4), cancels: make(chan struct{}, 4)}
}

func (h *testTerminalHandle) Input(_ context.Context, data []byte) error {
	h.inputs <- bytes.Clone(data)
	return nil
}

func (h *testTerminalHandle) Resize(_ context.Context, size domain.TerminalSize) error {
	h.sizes <- size
	return nil
}

func (h *testTerminalHandle) Cancel(context.Context) error {
	select {
	case h.cancels <- struct{}{}:
	default:
	}
	return nil
}

func (h *testTerminalHandle) Wait() domain.TerminalExit {
	defer close(h.waited)
	select {
	case result := <-h.result:
		return result
	case <-h.ctx.Done():
		return domain.TerminalExit{}
	}
}

func startTerminalService(t *testing.T, maxActive int, p *terminalFixtureProvider, wrap ...func(domain.Store) domain.Store) (*platform.Service, *store.Store, domain.Scope) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "workspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var ledger domain.Store = db
	for _, decorate := range wrap {
		ledger = decorate(ledger)
	}
	service := reopenTerminalService(t, filepath.Join(dir, "data"), ledger, maxActive, p)
	project, err := service.CreateProject(t.Context(), domain.ProjectInput{Name: "终端项目"}, key("终端项目"))
	if err != nil {
		t.Fatal(err)
	}
	channel, err := service.CreateChannel(t.Context(), project.ID, domain.ChannelInput{Name: "终端频道"}, key("终端频道"))
	if err != nil {
		t.Fatal(err)
	}
	return service, db, domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
}

func reopenTerminalService(t *testing.T, dataDir string, db domain.Store, maxActive int, p *terminalFixtureProvider) *platform.Service {
	t.Helper()
	service, err := platform.New(platform.Config{DataDir: dataDir, MaxActive: maxActive}, db, p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	if err := service.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	return service
}

func waitTerminalState(t *testing.T, s *platform.Service, scope domain.Scope, id domain.ID, state domain.TerminalState) domain.TerminalFrame {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		frame, notify, err := s.TerminalFrame(ctx, scope, id, 0)
		if err != nil {
			t.Fatal(err)
		}
		if frame.Run.State == state {
			return frame
		}
		select {
		case <-notify:
		case <-ctx.Done():
			t.Fatalf("terminal state = %s, want %s", frame.Run.State, state)
		}
	}
}

func terminalReceive[T any](t *testing.T, values <-chan T) T {
	t.Helper()
	select {
	case value := <-values:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("terminating test wait exceeded")
		var zero T
		return zero
	}
}

func terminalStartRequest() domain.TerminalStart {
	return domain.TerminalStart{ProviderID: terminalProviderID, TerminalSize: domain.TerminalSize{Rows: 24, Cols: 80}}
}

type gatedTerminalLedger struct {
	domain.Store
	enter  chan struct{}
	resume <-chan struct{}
	once   sync.Once
}

func (s *gatedTerminalLedger) Update(ctx context.Context, update func(domain.Transaction) error) error {
	return s.Store.Update(ctx, func(tx domain.Transaction) error {
		return update(gatedTerminalWrite{Transaction: tx, ctx: ctx, gate: s})
	})
}

type gatedTerminalWrite struct {
	domain.Transaction
	ctx  context.Context
	gate *gatedTerminalLedger
}

func (tx gatedTerminalWrite) UpdateTerminal(run domain.TerminalRun, state domain.TerminalState, lease domain.TerminalLease) error {
	if run.State == domain.TerminalUnknown {
		tx.gate.once.Do(func() { close(tx.gate.enter) })
		select {
		case <-tx.gate.resume:
		case <-tx.ctx.Done():
			return tx.ctx.Err()
		}
	}
	return tx.Transaction.UpdateTerminal(run, state, lease)
}

func prepareTerminal(t *testing.T, s *platform.Service, scope domain.Scope, window string) domain.TerminalProof {
	t.Helper()
	c, err := s.PrepareTerminal(t.Context(), scope, window)
	if err != nil || c.StreamID == "" || c.Generation == 0 || c.ExpiresAt == nil {
		t.Fatalf("prepare terminal: %v", err)
	}
	return domain.TerminalProof{WindowID: window, StreamID: c.StreamID, Generation: c.Generation}
}

func watchTerminal(t *testing.T, ctx context.Context, s *platform.Service, scope domain.Scope, id domain.ID, window string) (domain.TerminalStream, domain.TerminalProof) {
	t.Helper()
	stream, err := s.OpenTerminalStream(ctx, scope, id, window)
	if err != nil {
		t.Fatal(err)
	}
	frame, _, err := stream(0)
	if err != nil || frame.Control == nil || frame.Control.StreamID == "" || frame.Control.Generation == 0 {
		t.Fatalf("terminal window: %v", err)
	}
	return stream, domain.TerminalProof{WindowID: window, StreamID: frame.Control.StreamID, Generation: frame.Control.Generation}
}

func TestTerminalGatedLaunchScopedInputAndBoundedOutput(t *testing.T) {
	bound := make(chan domain.TerminalCallbacks, 4)
	permit, unblock := context.WithCancel(t.Context())
	defer unblock()
	handle := newTestTerminalHandle()
	var opened atomic.Int32
	p := &terminalFixtureProvider{testProvider: &testProvider{runs: make(chan domain.RunRequest, 8)}}
	p.open = func(ctx context.Context, _ domain.TerminalStart, callbacks domain.TerminalCallbacks) (domain.TerminalProcess, error) {
		opened.Add(1)
		handle.ctx = ctx
		if err := callbacks.Bind(fixtureTerminalLease); err != nil {
			return nil, err
		}
		bound <- callbacks
		select {
		case <-permit.Done():
			return handle, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	resume := make(chan struct{})
	gate := &gatedTerminalLedger{enter: make(chan struct{}), resume: resume}
	resumeOnce := sync.OnceFunc(func() { close(resume) })
	defer resumeOnce()
	s, db, scope := startTerminalService(t, 2, p, func(db domain.Store) domain.Store {
		gate.Store = db
		return gate
	})
	channel, err := s.CreateChannel(t.Context(), scope.ProjectID, domain.ChannelInput{Name: "其他频道"}, key("其他频道"))
	if err != nil {
		t.Fatal(err)
	}
	other := domain.Scope{ProjectID: scope.ProjectID, ChannelID: channel.ID}

	historyBefore, err := s.History(t.Context(), scope, domain.HistoryQuery{})
	if err != nil {
		t.Fatal(err)
	}
	req, idem := terminalStartRequest(), key("start terminal")
	requestCtx, disconnect := context.WithCancel(t.Context())
	run, err := s.StartTerminal(requestCtx, scope, req, prepareTerminal(t, s, scope, "main"), idem)
	disconnect()
	if err != nil || run.State != domain.TerminalStarting {
		t.Fatalf("start = %+v, %v", run, err)
	}
	callbacks := terminalReceive(t, bound)
	if err := db.View(t.Context(), func(r domain.Reader) error {
		record, err := r.Terminal(scope, run.ID)
		if err == nil && (record.Lease != fixtureTerminalLease || record.State != domain.TerminalStarting) {
			t.Fatalf("lease at gate = %+v", record)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	replay, err := s.StartTerminal(t.Context(), scope, req, prepareTerminal(t, s, scope, "main"), idem)
	if err != nil || replay.ID != run.ID || opened.Load() != 1 {
		t.Fatalf("replay = %+v, %v, opened = %d", replay, err, opened.Load())
	}
	changed := key("different payload")
	changed.Key = idem.Key
	if _, err := s.StartTerminal(t.Context(), scope, req, prepareTerminal(t, s, scope, "main"), changed); !errors.Is(err, domain.Conflict) {
		t.Fatalf("different start payload with same key = %v", err)
	}
	if _, err := s.StartTerminal(t.Context(), scope, req, prepareTerminal(t, s, scope, "main"), key("second launch")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("duplicate channel/provider launch = %v", err)
	}
	req.ProviderID = "test"
	if _, err := s.StartTerminal(t.Context(), scope, req, prepareTerminal(t, s, scope, "main"), key("wrong transport")); !errors.Is(err, domain.Unavailable) {
		t.Fatalf("automated runner allowed as a terminal: %v", err)
	}

	unblock()
	_, proof := watchTerminal(t, t.Context(), s, scope, run.ID, "main")
	waitTerminalState(t, s, scope, run.ID, domain.TerminalRunning)
	data := []byte("\x1b[A交互")
	input := domain.TerminalInput{Sequence: 1, Data: data}
	if err := s.TerminalInput(t.Context(), other, run.ID, input, proof); !errors.Is(err, domain.NotFound) {
		t.Fatalf("cross-channel input = %v", err)
	}
	if _, err := s.CancelTerminal(t.Context(), other, run.ID, proof, key("forged cancel")); !errors.Is(err, domain.NotFound) {
		t.Fatalf("cross-channel cancellation = %v", err)
	}
	if err := s.TerminalInput(t.Context(), scope, run.ID, input, proof); err != nil {
		t.Fatal(err)
	}
	if err := s.TerminalInput(t.Context(), scope, run.ID, input, proof); err != nil {
		t.Fatalf("replay input = %v", err)
	}
	if got := terminalReceive(t, handle.inputs); !bytes.Equal(got, data) {
		t.Fatalf("terminal got %q instead of %q", got, data)
	}
	select {
	case got := <-handle.inputs:
		t.Fatalf("input replay delivered twice: %q", got)
	default:
	}
	if err := s.TerminalInput(t.Context(), scope, run.ID, domain.TerminalInput{Sequence: 1, Data: []byte("changed")}, proof); !errors.Is(err, domain.Conflict) {
		t.Fatalf("input sequence reuse with another payload = %v", err)
	}
	resized := domain.TerminalSize{Rows: 42, Cols: 132}
	if err := s.ResizeTerminal(t.Context(), scope, run.ID, resized, proof); err != nil || terminalReceive(t, handle.sizes) != resized {
		t.Fatalf("resize = %v", err)
	}

	before, notify, err := s.TerminalFrame(t.Context(), scope, run.ID, 0)
	if err != nil || before.InputSequence != 1 || len(before.Data) != 0 {
		t.Fatalf("pre-output frame = %+v, %v", before, err)
	}
	const retained = 64 * 1024
	burst := append(bytes.Repeat([]byte("old"), 5000), bytes.Repeat([]byte{0x00, 0xff, 0x1b, 'Z'}, retained/4)...)
	callbacks.Output(burst)
	select {
	case <-notify:
	default:
		t.Fatal("output failed to notify a detached observer")
	}
	if frame, _, err := s.TerminalFrame(t.Context(), other, run.ID, 0); !errors.Is(err, domain.NotFound) || len(frame.Data) != 0 {
		t.Fatalf("cross-channel output = %+v, %v", frame, err)
	}
	after := uint64(0)
	var output []byte
	for after < uint64(len(burst)) {
		frame, _, err := s.TerminalFrame(t.Context(), scope, run.ID, after)
		if err != nil || frame.Next <= after || len(frame.Data) > 4*1024 || (after == 0) != frame.Gap {
			t.Fatalf("stream offset = %d, next = %d, gap = %t, bytes = %d, err = %v", after,
				frame.Next, frame.Gap, len(frame.Data), err)
		}
		output = append(output, frame.Data...)
		after = frame.Next
	}
	if !bytes.Equal(output, burst[len(burst)-retained:]) {
		t.Fatalf("retained output = %d bytes, expected exact last %d bytes", len(output), retained)
	}
	final := []byte("final buffered frame")
	callbacks.Output(final)
	callbackDone := make(chan struct{})
	go func() {
		callbacks.Disconnected()
		close(callbackDone)
	}()
	terminalReceive(t, gate.enter)
	select {
	case <-callbackDone:
	case <-time.After(time.Second):
		t.Fatal("disconnection callback is blocked by the ledger")
	}
	if before, _, err := s.TerminalFrame(t.Context(), scope, run.ID, after); err != nil || before.Run.State != domain.TerminalRunning {
		t.Fatalf("during ledger delay state must still be running: %+v, %v", before, err)
	}
	if err := s.TerminalInput(t.Context(), scope, run.ID, domain.TerminalInput{Sequence: 2, Data: data}, proof); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("input admitted after disconnect and before full settlement: %v", err)
	}
	if err := s.ResizeTerminal(t.Context(), scope, run.ID, resized, proof); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("resize admitted after disconnect and before full settlement: %v", err)
	}
	code := 0
	handle.result <- domain.TerminalExit{Drained: true, Code: &code}
	select {
	case <-handle.waited:
	case <-time.After(time.Second):
		t.Fatal("trusted exit collection is blocked by the ledger")
	}
	resumeOnce()
	exit := waitTerminalState(t, s, scope, run.ID, domain.TerminalExited).Run
	if exit.Code == nil || *exit.Code != 0 {
		t.Fatalf("observed exit = %+v", exit)
	}
	last, _, err := s.TerminalFrame(t.Context(), scope, run.ID, after)
	if err != nil || last.Run.State != domain.TerminalExited || last.InputSequence != 1 || !bytes.Equal(last.Data, final) {
		t.Fatalf("terminal receipt lost its remaining output: %+v, %v", last, err)
	}
	history, err := s.History(t.Context(), scope, domain.HistoryQuery{})
	if err != nil || !reflect.DeepEqual(historyBefore, history) {
		t.Fatalf("manual terminal emitted a chat message: %+v, %v", history.Items, err)
	}
	replayProof := prepareTerminal(t, s, scope, "reader")
	newProof := prepareTerminal(t, s, scope, "main")
	archived := true
	if _, err := s.UpdateChannel(t.Context(), scope, domain.ScopeUpdate{Archived: &archived}, key("archive terminal channel")); err != nil {
		t.Fatal(err)
	}
	replay, err = s.StartTerminal(t.Context(), scope, terminalStartRequest(), replayProof, idem)
	if err != nil || replay.ID != run.ID || opened.Load() != 1 {
		t.Fatalf("archived terminal start replay = %+v, %v, opened = %d", replay, err, opened.Load())
	}
	if _, err := s.StartTerminal(t.Context(), scope, terminalStartRequest(), newProof, key("archived terminal launch")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("archived new launch = %v", err)
	}
}

func TestTerminalUnknownAndCancellationHoldSchedulerCapacity(t *testing.T) {
	ready := make(chan domain.TerminalCallbacks, 1)
	handle := newTestTerminalHandle()
	p := &terminalFixtureProvider{testProvider: &testProvider{runs: make(chan domain.RunRequest, 8)}}
	p.open = func(ctx context.Context, _ domain.TerminalStart, callbacks domain.TerminalCallbacks) (domain.TerminalProcess, error) {
		handle.ctx = ctx
		if err := callbacks.Bind(fixtureTerminalLease); err != nil {
			return nil, err
		}
		ready <- callbacks
		return handle, nil
	}
	s, _, scope := startTerminalService(t, 1, p)
	run, err := s.StartTerminal(t.Context(), scope, terminalStartRequest(), prepareTerminal(t, s, scope, "main"), key("terminal capacity"))
	if err != nil {
		t.Fatal(err)
	}
	callbacks := terminalReceive(t, ready)
	waitTerminalState(t, s, scope, run.ID, domain.TerminalRunning)
	member, err := s.SaveMember(t.Context(), scope, "", domain.MemberInput{Name: "助手", Role: "协作", ProviderID: "test"}, key("助手"))
	if err != nil {
		t.Fatal(err)
	}
	message, err := s.SendMessage(t.Context(), scope, domain.MessageInput{
		Content: "请看看这条消息", RecipientMemberIDs: []domain.ID{member.ID},
	}, key("排队消息"))
	if err != nil || message.Message.ID == "" {
		t.Fatalf("queue the explicit response behind the terminal: %+v, %v", message, err)
	}
	_, proof := watchTerminal(t, t.Context(), s, scope, run.ID, "main")
	cancelled, err := s.CancelTerminal(t.Context(), scope, run.ID, proof, key("申请取消"))
	if err != nil || cancelled.State != domain.TerminalCancelRequested {
		t.Fatalf("cancel = %+v, %v", cancelled, err)
	}
	terminalReceive(t, handle.cancels)
	if _, err := s.StartTerminal(t.Context(), scope, terminalStartRequest(), prepareTerminal(t, s, scope, "main"), key("取消后另启")); !errors.Is(err, domain.Unavailable) {
		t.Fatalf("cancel request freed capacity: %v", err)
	}

	callbacks.Disconnected()
	waitTerminalState(t, s, scope, run.ID, domain.TerminalUnknown)
	p.inspect.Store(domain.ProcessAbsent)
	if _, err := s.ReconcileTerminal(t.Context(), scope, run.ID, proof, key("等待本地回执")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("reconciliation overtook the original driver's receipt: %v", err)
	}
	p.inspect.Store(domain.ProcessMatching)
	handle.result <- domain.TerminalExit{}
	if _, err := s.ReconcileTerminal(t.Context(), scope, run.ID, proof, key("仍在运行的对账")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("reconciled a matching process: %v", err)
	}
	select {
	case request := <-p.runs:
		t.Fatalf("unknown terminal freed scheduler slot: %+v", request)
	case <-time.After(650 * time.Millisecond):
	}
	p.inspect.Store(domain.ProcessAbsent)
	resolved, err := s.ReconcileTerminal(t.Context(), scope, run.ID, proof, key("确认缺席"))
	if err != nil || resolved.State != domain.TerminalFailed || resolved.Code != nil || resolved.Signal != 0 {
		t.Fatalf("absent with unobserved outcome = %+v, %v", resolved, err)
	}
	if request := terminalReceive(t, p.runs); request.ProviderID != "test" {
		t.Fatalf("provider %q woke instead of the queued assistant", request.ProviderID)
	}
}

func TestTerminalRestartRetainsBoundLeaseForReconciliation(t *testing.T) {
	p := &terminalFixtureProvider{testProvider: &testProvider{runs: make(chan domain.RunRequest, 8)}}
	s, db, scope := startTerminalService(t, 2, p)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC()
	bound := domain.TerminalRun{ID: "in-flight", Scope: scope, ProviderID: terminalProviderID,
		State: domain.TerminalStarting, CreatedAt: at, UpdatedAt: at}
	unbound := bound
	unbound.ID, unbound.ProviderID = "pre-launch", "another-terminal"
	if err := db.Update(t.Context(), func(tx domain.Transaction) error {
		if err := tx.InsertTerminal(unbound); err != nil {
			return err
		}
		if err := tx.InsertTerminal(bound); err != nil {
			return err
		}
		bound.Lease = fixtureTerminalLease
		return tx.UpdateTerminal(bound, domain.TerminalStarting, domain.TerminalLease{})
	}); err != nil {
		t.Fatal(err)
	}

	restarted := reopenTerminalService(t, t.TempDir(), db, 2, p)
	unknown, notify, err := restarted.TerminalFrame(t.Context(), scope, bound.ID, 617)
	if err != nil || unknown.Run.State != domain.TerminalUnknown || unknown.Run.Lease != fixtureTerminalLease ||
		unknown.Next != 617 || !unknown.Gap || notify != nil {
		t.Fatalf("recovered lease = %+v, %v", unknown, err)
	}
	failed := waitTerminalState(t, restarted, scope, unbound.ID, domain.TerminalFailed)
	if failed.Run.Lease.Bound() || failed.Run.Code != nil {
		t.Fatalf("pre-gate launch has unexpected execution evidence: %+v", failed)
	}
	if _, err := restarted.StartTerminal(t.Context(), scope, terminalStartRequest(), prepareTerminal(t, restarted, scope, "main"), key("绕过待对账运行")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("started another run alongside the recovered lease: %v", err)
	}
	p.inspect.Store(domain.ProcessAbsent)
	_, proof := watchTerminal(t, t.Context(), restarted, scope, bound.ID, "restarted")
	if _, err := restarted.ReconcileTerminal(t.Context(), scope, bound.ID, proof, key("旁观不能对账")); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("reconciled without control: %v", err)
	}
	control, err := restarted.ControlTerminal(t.Context(), scope, bound.ID, "take", proof)
	if err != nil || !control.Mine {
		t.Fatalf("acquire after restart: %v", err)
	}
	proof.Generation = control.Generation
	resolved, err := restarted.ReconcileTerminal(t.Context(), scope, bound.ID, proof, key("终端身份核验"))
	if err != nil || resolved.State != domain.TerminalFailed {
		t.Fatalf("recovered process release = %+v, %v", resolved, err)
	}
}

func TestTerminalCancellationBeforeBindingWithdrawsPermit(t *testing.T) {
	opening, bound := make(chan struct{}), make(chan error, 1)
	p := &terminalFixtureProvider{testProvider: &testProvider{runs: make(chan domain.RunRequest, 8)}}
	p.open = func(ctx context.Context, _ domain.TerminalStart, callbacks domain.TerminalCallbacks) (domain.TerminalProcess, error) {
		close(opening)
		<-ctx.Done()
		err := callbacks.Bind(fixtureTerminalLease)
		bound <- err
		return nil, err
	}
	s, _, scope := startTerminalService(t, 1, p)
	run, err := s.StartTerminal(t.Context(), scope, terminalStartRequest(), prepareTerminal(t, s, scope, "main"), key("启动前取消"))
	if err != nil {
		t.Fatal(err)
	}
	terminalReceive(t, opening)
	_, proof := watchTerminal(t, t.Context(), s, scope, run.ID, "main")
	requested, err := s.CancelTerminal(t.Context(), scope, run.ID, proof, key("撤回启动许可"))
	if err != nil || requested.State != domain.TerminalCancelRequested {
		t.Fatalf("pre-gate cancellation request = %+v, %v", requested, err)
	}
	if err := terminalReceive(t, bound); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled launch was permitted: %v", err)
	}
	finished := waitTerminalState(t, s, scope, run.ID, domain.TerminalCancelled).Run
	if finished.Lease.Bound() || finished.Code != nil || finished.Signal != 0 {
		t.Fatalf("withdrawn launch acquired execution evidence: %+v", finished)
	}
}
