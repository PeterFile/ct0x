package platform

import (
	"context"

	"agentworkspace/internal/domain"
)

func recordDirectFailure(tx domain.Transaction, t *domain.DirectTurn) error {
	var source domain.Message
	if t.Greeting == nil {
		var err error
		source, err = tx.DirectMessage(t.ChatID, t.MessageID)
		if err != nil {
			return err
		}
		if source.SourceKind == domain.SourcePlatform {
			if err := handoffTask(tx, *t, source); err != nil {
				return err
			}
		} else if source.SenderID != domain.LocalUser || source.SourceKind != domain.SourceUser || source.Sequence != t.ContextThrough || source.Scope != t.Scope {
			return domain.PreconditionFailed
		}
	}
	message := quotedMessage(t.Scope, domain.Platform, domain.SourcePlatform, t.Reason, source)
	message.DirectChatID = t.ChatID
	if _, err := tx.InsertDirectMessage(message); err != nil {
		return err
	}
	t.ReplyMessageID = message.ID
	return nil
}

func saveDirectOutcome(tx domain.Transaction, events *[]domain.Event, t domain.DirectTurn) error {
	if err := commitDirectOutcome(tx, events, t); err != nil {
		return err
	}
	return returnHandoff(tx, events, t)
}

func commitDirectOutcome(tx domain.Transaction, events *[]domain.Event, t domain.DirectTurn) error {
	withdrawn, err := tx.WithdrawDirectQuestions(t.ID, "", t.UpdatedAt)
	if err != nil {
		return err
	}
	for _, id := range withdrawn {
		emit(events, domain.EventDecision, domain.Scope{}, id)
	}
	switch t.State {
	case domain.RunFailed, domain.RunAborted, domain.RunNotStarted:
		if err := recordDirectFailure(tx, &t); err != nil {
			return err
		}
	}
	emit(events, domain.EventDirectChat, domain.Scope{}, t.ChatID)
	return updateDirectOutcome(tx, t)
}

func updateDirectOutcome(tx domain.Transaction, t domain.DirectTurn) error {
	if err := tx.UpdateDirectTurn(t, t.ClaimToken); err != nil {
		return err
	}
	return finishScheduledDirect(tx, t)
}

func (s *Service) directExitConfirmed(ctx context.Context, c domain.DirectChat, t domain.DirectTurn) bool {
	if t.State != domain.RunUnknown || t.ChatID != c.ID || t.ProjectID != c.ProjectID || t.ReplyMessageID != "" ||
		t.ClaimToken == "" || t.Route.ProviderID == "" || t.SessionID == "" || t.Process.PID != t.Process.PGID ||
		!reconcilable(t.Turn, t.Process) {
		return false
	}
	same := t.Generation == c.Session.Generation && t.SessionID == c.Session.ID
	rotated := t.Generation == c.Session.Generation+1 && t.SessionID != c.Session.ID && c.Session.Revision != ""
	if !same && !rotated {
		return false
	}
	if t.ProcessExitedAt != nil {
		return true
	}
	node, err := s.executionNode(c.NodeID)
	if err != nil || node.ID != s.defaultNode {
		return false
	}
	gated, ok := node.Transport.(domain.GatedLaunchProvider)
	if !ok {
		return false
	}
	boot, err := gated.LaunchBootID()
	if err != nil || boot == "" || boot != s.nodeLaunchBootID(node) {
		return false
	}
	if boot != t.Process.BootID {
		return true
	}
	state, err := node.Transport.Inspect(ctx, t.Route.ProviderID, t.Process)
	return err == nil && state == domain.ProcessAbsent
}

func (s *Service) ReconcileDirectChat(ctx context.Context, id domain.ID, in domain.DirectReconcileInput, m domain.Mutation) (domain.DirectReconcileResult, error) {
	var result domain.DirectReconcileResult
	if in.TurnID == "" {
		return result, domain.Invalid
	}
	var chat domain.DirectChat
	prior, err := view(ctx, s, func(r domain.Reader) (domain.DirectTurn, error) {
		var err error
		chat, err = s.activeDirectChat(r, id)
		if err != nil {
			return domain.DirectTurn{}, err
		}
		t, err := r.DirectTurn(in.TurnID)
		if err == nil && t.ChatID != id {
			return domain.DirectTurn{}, domain.NotFound
		}
		return t, err
	})
	if err != nil {
		return result, err
	}
	exited := s.directExitConfirmed(ctx, chat, prior)
	return mutateDirect(ctx, s, id, "reconcile_direct_chat", m, func(tx domain.Transaction, events *[]domain.Event, c domain.DirectChat) (domain.DirectReconcileResult, error) {
		t, err := tx.DirectTurn(in.TurnID)
		if err != nil {
			return result, err
		}
		if prior.State != domain.RunUnknown || t.State != domain.RunUnknown || directRef(c) != directRef(chat) || chat.Session != c.Session ||
			t.ChatID != c.ID || t.ProjectID != c.ProjectID || t.ClaimToken != prior.ClaimToken || t.Route != prior.Route ||
			t.Process != prior.Process || t.SessionID != prior.SessionID || t.Generation != prior.Generation ||
			t.MessageID != prior.MessageID || !t.UpdatedAt.Equal(prior.UpdatedAt) {
			return result, domain.Problem{Code: domain.PreconditionFailed, Message: "原私聊运行已变化，请刷新后重新核对"}
		}
		if !exited {
			return result, domain.Problem{Code: domain.PreconditionFailed, Message: "尚未确认原进程已退出，请稍后重新核对"}
		}
		t.UpdatedAt = now()
		if t.ProcessExitedAt == nil {
			t.ProcessExitedAt = &t.UpdatedAt
		}
		t.State, t.Reason = domain.RunFailed, "已确认工作中断，无法核实之前的操作是否生效。本轮按失败处理，未重发原消息。"
		if err := recordDirectFailure(tx, &t); err != nil {
			return result, err
		}
		if err := tx.ReconcileDirectTurn(t); err != nil {
			return result, err
		}
		if err := finishScheduledDirect(tx, t); err != nil {
			return result, err
		}
		if err := returnHandoff(tx, events, t); err != nil {
			return result, err
		}
		next := domain.DirectSession{ID: newID(), Generation: max(t.Generation, c.Session.Generation) + 1, Sandboxed: c.Session.Sandboxed}
		if err := tx.SaveDirectSession(c.ID, c.Session, next); err != nil {
			return result, err
		}
		result = domain.DirectReconcileResult{DirectChatID: c.ID, TurnID: t.ID, State: t.State}
		if err := tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: t.Scope, ActorID: domain.LocalUser, Type: "direct_chat_reconciled",
			EntityType: "direct_turn", EntityID: t.ID, Payload: auditPayload(result), CreatedAt: t.UpdatedAt}); err != nil {
			return result, err
		}
		emit(events, domain.EventDirectChat, domain.Scope{}, id)
		return result, nil
	})
}
