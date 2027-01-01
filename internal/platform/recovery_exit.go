package platform

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"agentworkspace/internal/domain"
)

func (s *Service) reconcileInterruptedRuns(ctx context.Context) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		turns, err := view(ctx, s, func(r domain.Reader) ([]domain.Turn, error) {
			return r.ActiveTurns()
		})
		if err == nil {
			for _, turn := range turns {
				if turn.ProcessExitedAt == nil && turn.State == domain.RunUnknown && turn.Process.PID > 1 &&
					turn.Process.PID == turn.Process.PGID && turn.Process.BootID != "" && turn.Process.StartedAt != "" {
					if err := s.reconcileInterruptedRun(ctx, turn); err != nil && ctx.Err() == nil &&
						!errors.Is(err, domain.NotFound) && !errors.Is(err, domain.PreconditionFailed) {
						slog.Warn("运行对账未完成", "turn_id", turn.ID, "error", err)
					}
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Service) reconcileInterruptedRun(ctx context.Context, expected domain.Turn) error {
	driver, err := view(ctx, s, func(r domain.Reader) (processDriver, error) {
		if err := requireRecoverableExecution(r, expected.Scope, expected.ID); err != nil {
			return processDriver{}, err
		}
		return s.resolveTurnDriver(r, expected)
	})
	if err != nil {
		return err
	}
	state, err := driver.inspect(ctx, expected.Process)
	if err != nil || state != domain.ProcessAbsent {
		return err
	}
	release := s.guardFiles("turn:" + string(expected.ID))
	defer release()
	var checked *projectViewRecovery
	canSettle := noUnverifiedWrites(expected)
	if canSettle && expected.TaskID == "" {
		checked, err = view(ctx, s, func(r domain.Reader) (*projectViewRecovery, error) {
			return readProjectViewRecovery(r, expected)
		})
		if err != nil {
			return err
		}
		if checked != nil {
			review, err := s.inspectProjectReconciliation(ctx, *checked)
			canSettle = err == nil && review == nil
		}
	}
	var finalState domain.RunState
	reason := "已核实进程退出且无未确认的写入，本轮未完成"
	if expected.CancelRequestedAt != nil {
		reason = "已核实进程退出且无未确认的写入，取消已生效"
	}
	if err := s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		turn, err := tx.Turn(expected.ID)
		if err != nil {
			return err
		}
		if turn.State != domain.RunUnknown || turn.ProcessExitedAt != nil || turn.SessionID != expected.SessionID ||
			turn.Process != expected.Process || turn.ClaimToken != expected.ClaimToken || !turn.UpdatedAt.Equal(expected.UpdatedAt) {
			return domain.PreconditionFailed
		}
		if err := requireRecoverableExecution(tx, turn.Scope, turn.ID); err != nil {
			return err
		}
		if _, err := tx.NativeWorkerRecord(turn.Scope, turn.ID); !errors.Is(err, domain.NotFound) {
			if err != nil {
				return err
			}
			return domain.PreconditionFailed
		}
		attempt, err := tx.TurnAttempt(turn.ID)
		if err != nil && !errors.Is(err, domain.NotFound) {
			return err
		}
		volume, err := readWorktreeVolume(tx, turn, attempt.ID)
		if err != nil || volume != nil {
			return err
		}
		at := now()
		if err := tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: turn.Scope, ActorID: domain.Platform,
			Type: "process_exit_verified", EntityType: "turn", EntityID: turn.ID, CreatedAt: at, Payload: auditPayload(turn.Process)}); err != nil {
			return err
		}
		if canSettle && turn.TaskID == "" {
			current, err := readProjectViewRecovery(tx, turn)
			if err != nil {
				return err
			}
			canSettle = checked == nil && current == nil || checked != nil && current != nil && *current == *checked
		}
		if !canSettle || !noUnverifiedWrites(turn) || attempt.Worktree != nil {
			emit(events, domain.EventTurn, turn.Scope, turn.ID)
			return nil
		}
		finalState = domain.RunFailedReconciled
		if turn.CancelRequestedAt != nil {
			finalState = domain.RunAbortedAfterCrash
		}
		batch, err := tx.TurnWakeups(turn.ID)
		if err != nil {
			return err
		}
		wakes := make([]domain.ID, 0, len(batch))
		for _, wake := range batch {
			wakes = append(wakes, wake.ID)
		}
		if err := tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: turn.Scope, ActorID: domain.Platform,
			Type: "execution_reconciled", EntityType: "turn", EntityID: turn.ID, CreatedAt: at,
			Payload: auditPayload(struct {
				Process domain.ProcessIdentity `json:"process"`
				Mode    domain.ReconcileMode   `json:"mode"`
				Wakeups []domain.ID            `json:"wakeup_ids"`
			}{turn.Process, domain.ReconcileNoWriteOps, wakes})}); err != nil {
			return err
		}
		turn.State, turn.Reason, turn.UpdatedAt = finalState, reason, at
		return settleReconciledRun(tx, events, turn)
	}); err != nil {
		return err
	}
	if finalState != "" {
		s.events.FinishLiveActivity(expected.ID, finalState, reason)
	}
	return nil
}

func noUnverifiedWrites(t domain.Turn) bool {
	r := t.Receipt
	if r == nil || r.State != domain.RunUnknown || r.Process != t.Process || !consistentWriteEvidence(*r) {
		return false
	}
	return r.WriteEvidence != domain.WriteInputNotSent || t.AcceptedAt == nil && t.ReplyMessageID == ""
}

func consistentWriteEvidence(r domain.ExecutionReceipt) bool {
	if r.ToolsCropped || r.NativeWorker != nil || r.WorktreeVolumeLease != nil || r.WorktreeVolumeLaunchStopped != nil {
		return false
	}
	switch r.WriteEvidence {
	case domain.WriteInputNotSent:
		return r.AcceptedAt == nil && len(r.Tools) == 0 && r.Usage == nil && r.FirstCallUsage == nil &&
			len(r.UsageCalls) == 0 && r.Accounting == nil && r.Text == ""
	case domain.WriteNoneConfirmed:
		for _, tool := range r.Tools {
			if tool.Kind != domain.LiveRead || tool.Uncertain {
				return false
			}
		}
		return true
	default:
		return false
	}
}
