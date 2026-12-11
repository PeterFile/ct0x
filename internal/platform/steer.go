package platform

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"agentworkspace/internal/domain"
)

func (s *Service) reserveMessageSteer(tx domain.Transaction, message domain.Message, targetTurnID domain.ID) error {
	turn, err := tx.Turn(targetTurnID)
	if err != nil {
		return err
	}
	if turn.Scope != message.Scope || turn.TaskID != "" || turn.SessionID == "" ||
		message.TaskID != "" || message.SenderID != domain.LocalUser || message.SourceKind != domain.SourceUser {
		return domain.Forbidden
	}
	for _, recipient := range message.RecipientMemberIDs {
		if recipient != turn.MemberID {
			return domain.Invalid
		}
	}
	session, err := tx.Session(turn.Scope, turn.SessionID)
	if err != nil {
		return err
	}
	member, err := tx.Member(turn.Scope, turn.MemberID)
	if err != nil {
		return err
	}
	if member.Status != domain.MemberActive || member.TaskID != "" || session.MemberID != member.ID || session.TaskID != "" {
		return domain.Forbidden
	}
	driver, err := s.steerProvider(tx, turn.ProjectID)
	if err != nil {
		return err
	}
	record := domain.SteerRecord{Scope: message.Scope, MessageID: message.ID, TurnID: turn.ID,
		SessionID: session.ID, MemberID: member.ID, Generation: session.Generation, ClaimToken: turn.ClaimToken,
		State: domain.SteerStatePending, UpdatedAt: now()}
	if turn.State == domain.RunRunning && driver != nil {
		record.Target, _ = driver.ActiveSteerTarget(session.ID, turn.ClaimToken)
	}
	return tx.InsertMessageSteer(record)
}

func (s *Service) steerProvider(r domain.Reader, project domain.ID) (domain.SteerProvider, error) {
	node, err := s.projectExecutionNode(r, project)
	if err != nil {
		return nil, err
	}
	driver, _ := node.Transport.(domain.SteerProvider)
	return driver, nil
}

func (s *Service) runCanSteer(job run) bool {
	if job.wakeup.TaskID != "" || job.session.ID == "" {
		return false
	}
	driver, ok := job.node.Transport.(domain.SteerProvider)
	if !ok {
		return false
	}
	_, ok = driver.ActiveSteerTarget(job.session.ID, job.turn.ClaimToken)
	return ok
}

func recoverMessageSteers(tx domain.Transaction, events *[]domain.Event) error {
	for {
		rows, err := tx.MessageSteers(domain.SteerStateSending, 64)
		if err != nil || len(rows) == 0 {
			return err
		}
		for _, record := range rows {
			if err := tx.UpdateMessageSteer(record.MessageID, record.State, domain.SteerStateUnknown, now()); err != nil {
				return err
			}
			emit(events, domain.EventMessage, record.Scope, record.MessageID)
		}
	}
}

func (s *Service) signalSteers() {
	select {
	case s.steerWake <- struct{}{}:
	default:
	}
}

func (s *Service) scheduleSteers(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	s.signalSteers()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-s.steerWake:
		}
		pending, err := view(ctx, s, func(r domain.Reader) ([]domain.SteerRecord, error) {
			return r.MessageSteers(domain.SteerStatePending, 16)
		})
		if err != nil {
			continue
		}
		for _, record := range pending {
			if err := s.deliverSteer(ctx, record); err != nil && ctx.Err() == nil {
				slog.Warn("追加输入处理失败", "message_id", record.MessageID, "error", err)
			}
		}
	}
}

func (s *Service) deliverSteer(ctx context.Context, record domain.SteerRecord) error {
	var driver domain.SteerProvider
	var request domain.SteerRequest
	err := s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		turn, err := tx.Turn(record.TurnID)
		if err != nil {
			return err
		}
		session, err := tx.Session(record.Scope, record.SessionID)
		if err != nil {
			return err
		}
		message, err := tx.Message(record.Scope, record.MessageID)
		if err != nil {
			return err
		}
		member, err := tx.Member(record.Scope, record.MemberID)
		if err != nil {
			return err
		}
		if err := requireActiveScope(tx, record.Scope); err == nil && turn.State == domain.RunRunning &&
			turn.ClaimToken == record.ClaimToken && turn.SessionID == record.SessionID &&
			session.Generation == record.Generation && record.Target.NativeTurnID != "" && member.Status == domain.MemberActive {
			driver, err = s.steerProvider(tx, record.ProjectID)
			if err != nil {
				return err
			}
		}
		request = domain.SteerRequest{SessionID: record.SessionID, ClaimToken: record.ClaimToken,
			Target: record.Target, Text: message.Content, MessageID: message.ID}
		return tx.UpdateMessageSteer(record.MessageID, domain.SteerStatePending, domain.SteerStateSending, now())
	})
	if err != nil {
		return err
	}
	receipt := domain.SteerReceipt{Outcome: domain.SteerRejected}
	if driver != nil {
		deadline, cancel := context.WithTimeout(ctx, 5*time.Second)
		receipt = driver.Steer(deadline, request)
		cancel()
	}
	outcome := classifySteerReceipt(record, receipt)
	if err := s.finishSteer(ctx, record, domain.SteerStateSending, outcome); err != nil {
		return err
	}
	if outcome != domain.SteerStateUnknown {
		return nil
	}
	reconciler, ok := driver.(domain.SteerReconciler)
	if !ok {
		return nil
	}
	deadline, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	outcome = classifySteerReceipt(record, reconciler.ReconcileSteer(deadline, request))
	if outcome == domain.SteerStateUnknown {
		return nil
	}
	return s.finishSteer(ctx, record, domain.SteerStateUnknown, outcome)
}

func classifySteerReceipt(record domain.SteerRecord, receipt domain.SteerReceipt) domain.SteerState {
	switch {
	case receipt.Outcome == domain.SteerAccepted && record.Target.NativeTurnID != "" &&
		receipt.NativeTurnID == record.Target.NativeTurnID:
		return domain.SteerStateAccepted
	case receipt.Outcome == domain.SteerRejected:
		return domain.SteerStateRejected
	default:
		return domain.SteerStateUnknown
	}
}

func (s *Service) finishSteer(ctx context.Context, record domain.SteerRecord, expected, outcome domain.SteerState) error {
	return s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		if err := tx.UpdateMessageSteer(record.MessageID, expected, outcome, now()); err != nil {
			return err
		}
		emit(events, domain.EventMessage, record.Scope, record.MessageID)
		if outcome == domain.SteerStateUnknown {
			return nil
		}
		message, err := tx.Message(record.Scope, record.MessageID)
		if err != nil {
			return err
		}
		if outcome == domain.SteerStateRejected {
			err := queueChatMessage(tx, events, message, record.MemberID)
			if errors.Is(err, domain.Forbidden) || errors.Is(err, domain.NotFound) {
				return nil
			}
			return err
		}
		at := now()
		delivery := domain.Delivery{ID: newID(), Scope: message.Scope, MessageID: message.ID, RecipientMemberID: record.MemberID,
			State: domain.DeliveryAccepted, CreatedAt: at, AckedAt: &at}
		if err := tx.InsertDelivery(delivery); err != nil {
			return err
		}
		emit(events, domain.EventDelivery, message.Scope, delivery.ID)
		return nil
	})
}
