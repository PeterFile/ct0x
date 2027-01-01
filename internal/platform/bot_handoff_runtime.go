package platform

import (
	"context"
	"errors"

	"agentworkspace/internal/domain"
)

func (s *Service) authorizeDelivery(ctx context.Context, r domain.Reader, delivery domain.DirectChat, turn domain.ID, a *directAdmission) error {
	h, err := r.DeliveryHandoff(turn)
	if err != nil {
		return err
	}
	if h.State != domain.HandoffSent || h.DeliveryChatID != delivery.ID || h.RecipientID != delivery.BotID ||
		delivery.Branch != nil || delivery.Session.NativeID != "" || delivery.Session.Delivered != 0 {
		return domain.Forbidden
	}
	source, err := r.DirectChat(h.SourceChatID)
	if err != nil {
		return err
	}
	if a.relay != nil {
		return s.authorizeRelay(ctx, r, source, h, a, *a.relay)
	}
	_, grant, err := handoffGrant(r, source, h, *a)
	if err != nil {
		return err
	}
	if h.Grant != grant {
		return staleHandoff
	}
	return nil
}

func handoffTask(r domain.Reader, t domain.DirectTurn, m domain.Message) error {
	h, err := r.DeliveryHandoff(t.ID)
	if err != nil {
		return err
	}
	if h.DeliveryChatID != t.ChatID || m.ID != t.MessageID || m.DirectChatID != t.ChatID ||
		m.SourceKind != domain.SourcePlatform || m.SenderID != domain.Platform || m.InheritedAuthor != "" ||
		m.Content != h.Content || m.Sequence != t.ContextThrough || m.Scope != t.Scope {
		return domain.Forbidden
	}
	return nil
}

func returnHandoff(tx domain.Transaction, events *[]domain.Event, t domain.DirectTurn) error {
	h, err := tx.DeliveryHandoff(t.ID)
	if errors.Is(err, domain.NotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	prior := h.State
	if prior == domain.HandoffReported || prior == domain.HandoffUnknown && t.State == domain.RunUnknown {
		return nil
	}
	source, err := tx.DirectChat(h.SourceChatID)
	if errors.Is(err, domain.NotFound) || err == nil && source.ReadOnly {
		return nil
	}
	if err != nil {
		return err
	}
	if source.BotID != h.SenderID || source.ProjectID != t.ProjectID || source.Handoff || h.DeliveryChatID != t.ChatID ||
		prior != domain.HandoffSent && prior != domain.HandoffUnknown {
		return domain.PreconditionFailed
	}
	plan, err := tx.RelayForHandoff(source.ID, h.ID)
	if err == nil {
		return failedRelay(tx, events, source, plan, h, t)
	}
	if !errors.Is(err, domain.NotFound) {
		return err
	}
	if t.State == domain.RunUnknown {
		h.State = domain.HandoffUnknown
		if err := tx.AdvanceBotHandoff(h, prior); err != nil {
			return err
		}
		return handoffNotice(tx, events, source, contactParts("", h.RecipientID, h.RecipientName, " 的交接结果未知，请在交接会话核对原执行")...)
	}
	original, err := tx.DirectMessage(source.ID, h.ID)
	if err != nil {
		return err
	}
	var report domain.Message
	if t.State == domain.RunSucceeded {
		reply, err := tx.DirectMessage(t.ChatID, t.ReplyMessageID)
		if err != nil {
			return err
		}
		if reply.SourceKind != domain.SourceMember || reply.SenderID != h.RecipientID || reply.Scope != t.Scope {
			return domain.PreconditionFailed
		}
		if err := handoffNotice(tx, events, source, contactParts("收到 ", h.RecipientID, h.RecipientName, " 的回复")...); err != nil {
			return err
		}
		report = quotedMessage(t.Scope, h.RecipientID, domain.SourceMember, reply.Content, original)
	} else {
		report = quotedMessage(t.Scope, domain.Platform, domain.SourcePlatform, h.RecipientName+" 未完成交接，"+t.Reason, original)
	}
	report.DirectChatID = source.ID
	if _, err := tx.InsertDirectMessage(report); err != nil {
		return err
	}
	if report.SourceKind == domain.SourcePlatform {
		if err := recordDirectBotParts(tx, report, contactParts("", h.RecipientID, h.RecipientName, " 未完成交接，"+t.Reason)...); err != nil {
			return err
		}
	}
	h.State, h.ReportID = domain.HandoffReported, report.ID
	emit(events, domain.EventDirectChat, domain.Scope{}, source.ID)
	return tx.AdvanceBotHandoff(h, prior)
}
