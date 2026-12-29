package platform

import (
	"context"
	"crypto/sha256"
	"log/slog"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/remote"
)

const terminalEvent domain.EventType = "terminal"
const recentTerminalBuffers = 32

var _ domain.TerminalService = (*Service)(nil)

func validateTerminalScope(r domain.Reader, scope domain.Scope) error {
	if scope.ProjectID == "" || scope.ChannelID == "" {
		return domain.Invalid
	}
	_, err := r.Channel(scope)
	return err
}

func (s *Service) Terminals(ctx context.Context, scope domain.Scope) ([]domain.TerminalRun, error) {
	return view(ctx, s, func(r domain.Reader) ([]domain.TerminalRun, error) {
		if err := validateTerminalScope(r, scope); err != nil {
			return nil, err
		}
		return r.Terminals(scope)
	})
}

func (s *Service) terminal(ctx context.Context, scope domain.Scope, id domain.ID) (domain.TerminalRun, error) {
	return view(ctx, s, func(r domain.Reader) (domain.TerminalRun, error) {
		if err := validateTerminalScope(r, scope); err != nil {
			return domain.TerminalRun{}, err
		}
		return r.Terminal(scope, id)
	})
}

func (s *Service) terminalLive(id domain.ID) *terminalRuntime {
	s.terminalMu.Lock()
	defer s.terminalMu.Unlock()
	return s.terminals[id]
}

func (s *Service) TerminalFrame(ctx context.Context, scope domain.Scope, id domain.ID, after uint64) (domain.TerminalFrame, <-chan struct{}, error) {
	live := s.terminalLive(id)
	var notify <-chan struct{}
	if live != nil {
		notify = live.notification()
	}
	run, err := s.terminal(ctx, scope, id)
	if err != nil {
		return domain.TerminalFrame{}, nil, err
	}
	if live == nil {
		return domain.TerminalFrame{Run: run, Offset: after, Next: after, Gap: run.Lease.Bound()}, nil, nil
	}
	frame, err := live.frame(after)
	if err != nil {
		return domain.TerminalFrame{}, nil, err
	}
	frame.Run = run
	return frame, notify, nil
}

func (s *Service) StartTerminal(ctx context.Context, scope domain.Scope, in domain.TerminalStart, proof domain.TerminalProof, m domain.Mutation) (domain.TerminalRun, error) {
	if in.ProviderID == "" || !in.TerminalSize.Valid() {
		return domain.TerminalRun{}, domain.Invalid
	}
	node, err := s.scopedExecutionNode(ctx, scope.ProjectID)
	if err != nil {
		return domain.TerminalRun{}, err
	}
	driver, supported := node.Transport.(domain.TerminalDriver)
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if !supported || s.closed || s.runtime == nil || s.runtime.Err() != nil {
		return domain.TerminalRun{}, domain.Unavailable
	}

	status := s.nodeProviderStatus(node, in.ProviderID)
	s.terminalMu.Lock()
	defer s.terminalMu.Unlock()
	s.executionAdmission.Lock()
	defer s.executionAdmission.Unlock()
	window := terminalWindow{device: remote.DeviceID(ctx), id: proof.WindowID}
	permit, ok := s.terminalStarts[window]
	if !ok || permit.scope != scope || permit.id != proof.StreamID || proof.Generation != 1 || !s.terminalEnabled(ctx) || !time.Now().Before(permit.expires) {
		return domain.TerminalRun{}, domain.Forbidden
	}
	delete(s.terminalStarts, window)
	var created bool
	run, err := guardedMutation(ctx, s, "start_terminal", domain.LocalUser, scope.ChannelID, m, func(tx domain.Transaction) error {
		return validateTerminalScope(tx, scope)
	}, func(tx domain.Transaction, events *[]domain.Event) (domain.TerminalRun, error) {
		if err := requireActiveScope(tx, scope); err != nil {
			return domain.TerminalRun{}, err
		}
		if !status.Capabilities.Terminal || status.Install != domain.InstallPresent {
			return domain.TerminalRun{}, domain.Unavailable
		}
		active, err := tx.ActiveTurns()
		if err != nil {
			return domain.TerminalRun{}, err
		}
		if err := s.checkRunCapacity(tx, occupiedSlots(active)); err != nil {
			return domain.TerminalRun{}, err
		}
		at := now()
		run := domain.TerminalRun{ID: newID(), Scope: scope, ProviderID: in.ProviderID,
			State: domain.TerminalStarting, CreatedAt: at, UpdatedAt: at}
		if err := tx.InsertTerminal(run); err != nil {
			return domain.TerminalRun{}, err
		}
		created = true
		emit(events, terminalEvent, scope, run.ID)
		return run, nil
	})
	if err != nil || !created {
		return run, err
	}
	runCtx, cancel := context.WithCancel(s.runtime)
	live := &terminalRuntime{notify: make(chan struct{}), cancelOpening: cancel}
	live.control.Lock()
	live.setOwner(&terminalViewer{window: window})
	live.control.Unlock()
	s.terminals[run.ID] = live
	s.wg.Go(func() {
		defer cancel()
		s.executeTerminal(runCtx, driver, run, in, live)
	})
	return run, nil
}

func occupiedSlots(turns []domain.Turn) int {
	count := 0
	for _, t := range turns {
		if t.State != domain.RunUnknown || t.ProcessExitedAt == nil {
			count++
		}
	}
	return count
}

func (s *Service) checkRunCapacity(tx domain.Transaction, activeTurns int) error {
	active := activeTurns + s.activeCompactions
	if active >= s.cfg.MaxActive {
		return domain.Unavailable
	}
	activeTerminals, err := tx.CountActiveTerminals()
	if err != nil {
		return err
	}
	direct, err := tx.CountActiveDirectTurns()
	if err != nil {
		return err
	}
	if active+activeTerminals+direct >= s.cfg.MaxActive {
		return domain.Unavailable
	}
	return nil
}

func validTerminalLease(lease domain.TerminalLease) bool {
	process, worker := lease.Process, lease.Worker
	validProcess := process.PID > 1 && process.PGID == process.PID && process.StartedAt != "" && process.BootID != ""
	if worker == (domain.NativeWorkerIdentity{}) {
		return validProcess
	}
	return process == (domain.ProcessIdentity{}) &&
		worker.PID > 1 && worker.StartedAt != "" && worker.BootID != "" && worker.PIDNamespace != "" &&
		worker.NetworkNamespace != "" && worker.LandlockABI >= 4
}

func (s *Service) executeTerminal(ctx context.Context, driver domain.TerminalDriver, run domain.TerminalRun, start domain.TerminalStart, live *terminalRuntime) {
	settled := false
	defer func() {
		live.mu.Lock()
		live.process, live.cancelOpening = nil, nil
		live.signalLocked()
		live.mu.Unlock()
		if settled {
			s.retainTerminal(run.ID)
		}
	}()
	disconnected := make(chan struct{}, 1)
	process, err := driver.OpenTerminal(ctx, start, domain.TerminalCallbacks{
		Bind: func(lease domain.TerminalLease) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !validTerminalLease(lease) {
				return domain.Invalid
			}
			return s.updateTerminal(ctx, run, live, func(current *domain.TerminalRun) (bool, error) {
				if current.State != domain.TerminalStarting || current.Lease.Bound() {
					return false, domain.PreconditionFailed
				}
				current.Lease = lease
				return true, nil
			})
		},
		Output: live.output,
		Disconnected: func() {
			live.closeControls()
			select {
			case disconnected <- struct{}{}:
			default:
			}
		},
	})
	if err != nil || process == nil {
		settled = s.recordTerminal(ctx, run, live, func(current *domain.TerminalRun) {
			switch {
			case current.Lease.Bound():
				current.State, current.Reason = domain.TerminalUnknown, "终端启动结果未知，等待执行对账"
			case current.State == domain.TerminalCancelRequested:
				current.State = domain.TerminalCancelled
			default:
				current.State, current.Reason = domain.TerminalFailed, "终端未能启动"
			}
		})
		return
	}

	live.mu.Lock()
	live.process, live.cancelOpening = process, nil
	cancelRequested := live.wantCancel
	live.mu.Unlock()
	waited := make(chan domain.TerminalExit, 1)
	go func() {
		exit := process.Wait()
		live.closeControls()
		waited <- exit
	}()
	shutdownSignal := make(chan struct{})
	stopCancel := context.AfterFunc(ctx, func() {
		defer close(shutdownSignal)
		_ = signalTerminalCancellation(ctx, live)
	})
	if cancelRequested && ctx.Err() == nil {
		_ = signalTerminalCancellation(ctx, live)
	}
	s.recordTerminal(ctx, run, live, func(current *domain.TerminalRun) {
		if current.State == domain.TerminalStarting && current.Lease.Bound() && live.controlProcess() != nil {
			current.State = domain.TerminalRunning
		}
	})
	var exit domain.TerminalExit
	select {
	case exit = <-waited:
	case <-disconnected:
		select {
		case exit = <-waited:
		default:
			s.recordTerminal(ctx, run, live, func(current *domain.TerminalRun) {
				if current.Lease.Bound() {
					current.State, current.Reason = domain.TerminalUnknown, "终端连接中断，尚未确认执行结束"
				}
			})
			exit = <-waited
		}
	}
	if !stopCancel() {
		<-shutdownSignal
	}
	settled = s.recordTerminal(ctx, run, live, func(current *domain.TerminalRun) {
		settleTerminal(current, exit)
	})
}

func settleTerminal(run *domain.TerminalRun, exit domain.TerminalExit) {
	if !run.Lease.Bound() || !exit.Drained || exit.Signal < 0 || (exit.Code != nil && (exit.Signal != 0 || *exit.Code < 0)) ||
		(!exit.Cancelled && exit.Signal == 0 && exit.Code == nil) {
		run.State, run.Reason = domain.TerminalUnknown, "未收到可核验的退出证据，等待执行对账"
		return
	}
	run.Code, run.Signal, run.Reason = exit.Code, exit.Signal, ""
	switch {
	case exit.Cancelled:
		run.State = domain.TerminalCancelled
	case exit.Code != nil && *exit.Code == 0:
		run.State = domain.TerminalExited
	default:
		run.State, run.Reason = domain.TerminalFailed, "终端进程异常退出"
	}
}

func (s *Service) updateTerminal(ctx context.Context, run domain.TerminalRun, live *terminalRuntime, change func(*domain.TerminalRun) (bool, error)) error {
	changed := false
	err := s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		current, err := tx.Terminal(run.Scope, run.ID)
		if err != nil {
			return err
		}
		prior := current
		changed, err = change(&current)
		if err != nil || !changed {
			return err
		}
		return saveTerminal(tx, events, &current, prior)
	})
	if err == nil && changed {
		live.signal()
	}
	return err
}

func (s *Service) recordTerminal(ctx context.Context, run domain.TerminalRun, live *terminalRuntime, change func(*domain.TerminalRun)) (settled bool) {
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.updateTerminal(writeCtx, run, live, func(current *domain.TerminalRun) (bool, error) {
		if !current.State.Active() {
			return false, nil
		}
		prior := *current
		change(current)
		settled = !current.State.Active()
		return *current != prior, nil
	}); err != nil {
		slog.Error("保存终端运行状态失败", "terminal_id", run.ID, "error", err)
		return false
	}
	return settled
}

func saveTerminal(tx domain.Transaction, events *[]domain.Event, run *domain.TerminalRun, prior domain.TerminalRun) error {
	run.UpdatedAt = now()
	if err := tx.UpdateTerminal(*run, prior.State, prior.Lease); err != nil {
		return err
	}
	emit(events, terminalEvent, run.Scope, run.ID)
	return nil
}

func (s *Service) retainTerminal(id domain.ID) {
	s.terminalMu.Lock()
	defer s.terminalMu.Unlock()
	s.finishedTerminals = append(s.finishedTerminals, id)
	if len(s.finishedTerminals) > recentTerminalBuffers {
		delete(s.terminals, s.finishedTerminals[0])
		s.finishedTerminals = s.finishedTerminals[1:]
	}
}

func signalTerminalCancellation(ctx context.Context, live *terminalRuntime) error {
	signalCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	return live.cancel(signalCtx)
}

func (s *Service) CancelTerminal(ctx context.Context, scope domain.Scope, id domain.ID, proof domain.TerminalProof, m domain.Mutation) (domain.TerminalRun, error) {
	live := s.terminalLive(id)
	if live == nil {
		return domain.TerminalRun{}, domain.PreconditionFailed
	}
	live.control.Lock()
	defer live.control.Unlock()
	var changed bool
	run, err := guardedMutation(ctx, s, "cancel_terminal:"+string(id), domain.LocalUser, scope.ChannelID, m, func(tx domain.Transaction) error {
		if err := requireActiveScope(tx, scope); err != nil {
			return err
		}
		current, err := tx.Terminal(scope, id)
		if err != nil {
			return err
		}
		return s.checkOwner(ctx, live, current, proof)
	}, func(tx domain.Transaction, events *[]domain.Event) (domain.TerminalRun, error) {
		run, err := tx.Terminal(scope, id)
		if err != nil {
			return run, err
		}
		if run.State == domain.TerminalCancelRequested {
			return run, nil
		}
		if run.State != domain.TerminalStarting && run.State != domain.TerminalRunning &&
			(run.State != domain.TerminalUnknown || live.getProcess() == nil) {
			return domain.TerminalRun{}, domain.PreconditionFailed
		}
		prior := run
		run.State, run.Reason = domain.TerminalCancelRequested, ""
		if err := saveTerminal(tx, events, &run, prior); err != nil {
			return domain.TerminalRun{}, err
		}
		changed = true
		return run, nil
	})
	if err == nil && changed {
		live.signal()
		if signalTerminalCancellation(ctx, live) != nil {
			s.recordTerminal(ctx, run, live, func(current *domain.TerminalRun) {
				if current.State == domain.TerminalCancelRequested && current.Lease.Bound() {
					current.State, current.Reason = domain.TerminalUnknown, "取消信号结果未知，等待执行对账"
				}
			})
		}
	}
	return run, err
}

func (s *Service) ReconcileTerminal(ctx context.Context, scope domain.Scope, id domain.ID, proof domain.TerminalProof, m domain.Mutation) (domain.TerminalRun, error) {
	if remote.DeviceID(ctx) != "" {
		return domain.TerminalRun{}, domain.Forbidden
	}
	live := s.terminalLive(id)
	if live == nil {
		return domain.TerminalRun{}, domain.PreconditionFailed
	}
	settled := false
	live.control.Lock()
	defer func() {
		live.control.Unlock()
		if settled {
			s.retainTerminal(id)
		}
	}()
	prior, err := s.activeTerminal(ctx, scope, id)
	if err != nil {
		return domain.TerminalRun{}, err
	}
	if err := s.checkOwner(ctx, live, prior, proof); err != nil {
		return domain.TerminalRun{}, err
	}
	var observed domain.ProcessState
	var inspectErr error
	if !live.ownsExecution() && prior.Lease.Bound() &&
		(prior.State == domain.TerminalUnknown || prior.State == domain.TerminalCancelRequested) {
		node, err := s.scopedExecutionNode(ctx, prior.ProjectID)
		if err != nil {
			return domain.TerminalRun{}, domain.PreconditionFailed
		}
		if driver, ok := node.Transport.(domain.TerminalDriver); ok {
			observed, inspectErr = driver.InspectTerminal(ctx, prior.ProviderID, prior.Lease)
		} else {
			inspectErr = domain.Unavailable
		}
	}
	var changed bool
	run, err := mutate(ctx, s, "reconcile_terminal:"+string(id), domain.LocalUser, scope.ChannelID, m, func(tx domain.Transaction, events *[]domain.Event) (domain.TerminalRun, error) {
		if inspectErr != nil {
			return domain.TerminalRun{}, inspectErr
		}
		current, err := tx.Terminal(scope, id)
		if err != nil {
			return current, err
		}
		if err := s.checkOwner(ctx, live, current, proof); err != nil {
			return domain.TerminalRun{}, err
		}
		if observed != domain.ProcessAbsent || current.State != prior.State || current.Lease != prior.Lease {
			return domain.TerminalRun{}, domain.PreconditionFailed
		}
		current.State, current.Reason = domain.TerminalFailed, "已确认终端进程退出，未收到退出回执"
		if err := saveTerminal(tx, events, &current, prior); err != nil {
			return domain.TerminalRun{}, err
		}
		if err := tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: scope, ActorID: domain.LocalUser,
			Type: "terminal_reconciled", EntityType: "terminal", EntityID: id, Payload: []byte(`{"process":"absent"}`), CreatedAt: current.UpdatedAt}); err != nil {
			return domain.TerminalRun{}, err
		}
		changed = true
		return current, nil
	})
	settled = err == nil && changed
	if settled {
		live.setOwner(nil)
	}
	return run, err
}

func (s *Service) TerminalInput(ctx context.Context, scope domain.Scope, id domain.ID, input domain.TerminalInput, proof domain.TerminalProof) error {
	if input.Sequence == 0 || len(input.Data) == 0 || len(input.Data) > terminalChunkSize {
		return domain.Invalid
	}
	return s.controlTerminal(ctx, scope, id, proof, func(live *terminalRuntime, process domain.TerminalProcess) error {
		digest := sha256.Sum256(input.Data)
		live.mu.Lock()
		prior := live.lastInput
		if input.Sequence == prior && proof.Generation == live.inputGeneration && digest == live.inputHash {
			live.mu.Unlock()
			return live.inputErr
		}
		if input.Sequence != prior+1 {
			live.mu.Unlock()
			return domain.Conflict
		}
		live.lastInput, live.inputHash, live.inputGeneration = input.Sequence, digest, proof.Generation
		live.signalLocked()
		live.mu.Unlock()
		live.inputErr = process.Input(ctx, input.Data)
		return live.inputErr
	})
}

func (s *Service) ResizeTerminal(ctx context.Context, scope domain.Scope, id domain.ID, size domain.TerminalSize, proof domain.TerminalProof) error {
	if !size.Valid() {
		return domain.Invalid
	}
	return s.controlTerminal(ctx, scope, id, proof, func(_ *terminalRuntime, process domain.TerminalProcess) error {
		return process.Resize(ctx, size)
	})
}

func (s *Service) controlTerminal(ctx context.Context, scope domain.Scope, id domain.ID, proof domain.TerminalProof, command func(*terminalRuntime, domain.TerminalProcess) error) error {
	live := s.terminalLive(id)
	if live != nil {
		live.control.Lock()
		defer live.control.Unlock()
	}
	run, err := s.activeTerminal(ctx, scope, id)
	if err != nil {
		return err
	}
	if live == nil || run.State != domain.TerminalRunning {
		return domain.PreconditionFailed
	}
	process := live.controlProcess()
	if process == nil {
		return domain.PreconditionFailed
	}
	if err := s.checkOwner(ctx, live, run, proof); err != nil {
		return err
	}
	return command(live, process)
}

func recoverTerminals(tx domain.Transaction, events *[]domain.Event) error {
	active, err := tx.ActiveTerminals()
	if err != nil {
		return err
	}
	for _, run := range active {
		if run.State == domain.TerminalUnknown {
			continue
		}
		prior := run
		if !run.Lease.Bound() && (run.State == domain.TerminalStarting || run.State == domain.TerminalCancelRequested) {
			run.State, run.Reason = domain.TerminalFailed, "服务重启前未启动终端"
		} else {
			run.State, run.Reason = domain.TerminalUnknown, "服务重启，等待终端执行对账"
		}
		if err := saveTerminal(tx, events, &run, prior); err != nil {
			return err
		}
	}
	return nil
}
