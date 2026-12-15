package platform

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/scheduler"
)

func (s *Service) reconcileInterruptedChats(ctx context.Context) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		turns, err := view(ctx, s, func(r domain.Reader) ([]domain.Turn, error) {
			return r.ActiveTurns()
		})
		if err == nil {
			for _, turn := range turns {
				if turn.TaskID == "" && turn.State == domain.RunUnknown && turn.Process.PID > 1 &&
					turn.Process.PID == turn.Process.PGID && turn.Process.BootID != "" && turn.Process.StartedAt != "" {
					if err := s.reconcileInterruptedChat(ctx, turn); err != nil && ctx.Err() == nil &&
						!errors.Is(err, domain.NotFound) && !errors.Is(err, domain.PreconditionFailed) {
						slog.Warn("聊天对账未完成", "turn_id", turn.ID, "error", err)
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

func (s *Service) reconcileInterruptedChat(ctx context.Context, expected domain.Turn) error {
	node, err := view(ctx, s, func(r domain.Reader) (*executionNode, error) {
		if err := requireRecoverableExecution(r, expected.Scope, expected.ID); err != nil {
			return nil, err
		}
		return s.projectExecutionNode(r, expected.ProjectID)
	})
	if err != nil {
		return err
	}
	state, err := node.Transport.Inspect(ctx, expected.Process)
	if err != nil || state != domain.ProcessAbsent {
		return err
	}
	finalState := domain.RunFailedReconciled
	reason := "已核对进程组退出，本轮回复未完成"
	if expected.CancelRequestedAt != nil {
		finalState, reason = domain.RunAbortedAfterCrash, "已核对进程组退出，取消已生效"
	}
	if err := s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		turn, err := tx.Turn(expected.ID)
		if err != nil {
			return err
		}
		if turn.State != domain.RunUnknown || turn.TaskID != "" || turn.SessionID != expected.SessionID ||
			turn.Process != expected.Process || turn.ClaimToken != expected.ClaimToken {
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
		claims, err := tx.Claims(turn.ID)
		if err != nil {
			return err
		}
		ops, err := tx.Operations(turn.ID)
		if err != nil {
			return err
		}
		if len(claims) != 0 || slices.ContainsFunc(ops, func(op domain.WorkspaceOperation) bool {
			return scheduler.PendingWrite(op.Outcome)
		}) {
			return domain.PreconditionFailed
		}
		batch, err := tx.TurnWakeups(turn.ID)
		if err != nil {
			return err
		}
		wakes := make([]domain.ID, 0, len(batch))
		for _, wake := range batch {
			wakes = append(wakes, wake.ID)
		}
		at := now()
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
		if err := tx.UpdateTurn(turn, turn.ClaimToken); err != nil {
			return err
		}
		if err := settleRunBatch(tx, events, turn, domain.WakeupSettled); err != nil {
			return err
		}
		emit(events, domain.EventTurn, turn.Scope, turn.ID)
		return nil
	}); err != nil {
		return err
	}
	s.events.FinishLiveActivity(expected.ID, finalState, reason)
	return nil
}
