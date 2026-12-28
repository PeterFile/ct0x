package platform

import (
	"context"
	"errors"

	"agentworkspace/internal/domain"
)

func scheduledDeliveryStatus(r domain.Reader, d domain.ScheduledDelivery) (domain.ScheduleRunState, domain.ID, error) {
	var t domain.Turn
	var err error
	switch {
	case d.BoundTurnID != "":
		t, err = r.Turn(d.BoundTurnID)
	case d.WakeupState == domain.WakeupPending && d.ConsumedTurnID == "":
		return "", "", nil
	default:
		t, err = r.LastDeliveryTurn(d.Scope, d.DeliveryID)
		if errors.Is(err, domain.NotFound) && d.ConsumedTurnID != "" {
			t, err = r.Turn(d.ConsumedTurnID)
		}
	}
	if errors.Is(err, domain.NotFound) {
		if d.WakeupState == domain.WakeupSettled || d.WakeupState == domain.WakeupSuppressed || d.DeliveryState == domain.DeliveryFailed {
			return domain.ScheduleFailed, "", nil
		}
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	if t.Scope != d.Scope {
		return "", "", domain.PreconditionFailed
	}
	switch t.State {
	case domain.RunStarting, domain.RunRunning, domain.RunCancelRequested:
		return "", "", nil
	case domain.RunUnknown:
		return domain.ScheduleUnknown, t.ID, nil
	case domain.RunSucceeded:
		return domain.ScheduleSucceeded, t.ID, nil
	case domain.RunFailed, domain.RunNotStarted, domain.RunAborted, domain.RunTruncated, domain.RunFailedReconciled, domain.RunAbortedAfterCrash:
		return domain.ScheduleFailed, t.ID, nil
	default:
		return "", "", domain.PreconditionFailed
	}
}

func (s *Service) finishScheduledDelivery(ctx context.Context, id domain.ID) error {
	return s.update(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
		items, err := tx.ScheduledDeliveries(id)
		if err != nil || len(items) == 0 {
			return err
		}
		d := items[0]
		state, turn, err := scheduledDeliveryStatus(tx, d)
		if err != nil || state == "" || state == d.RunState {
			return err
		}
		run, err := tx.ScheduleRun(d.RunID)
		if err != nil {
			return err
		}
		if run.ChannelResult == nil || run.ChannelResult.DeliveryID != d.DeliveryID {
			return domain.PreconditionFailed
		}
		run.ChannelResult.TurnID = turn
		reason := ""
		switch state {
		case domain.ScheduleUnknown:
			reason = "执行结果待核对，请查看原频道的执行记录，未重发"
		case domain.ScheduleFailed:
			reason = "本次投递未能完成，请查看原消息和执行记录"
		}
		return settleSchedule(tx, run, state, reason)
	})
}
