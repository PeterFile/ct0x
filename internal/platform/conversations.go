package platform

import (
	"context"

	"agentworkspace/internal/domain"
)

func (s *Service) Conversations(ctx context.Context) (domain.Conversations, error) {
	return view(ctx, s, func(r domain.Reader) (domain.Conversations, error) { return r.Conversations() })
}

func (s *Service) SetConversationPin(ctx context.Context, pin domain.ConversationPin, m domain.Mutation) (domain.ConversationPin, error) {
	scope := domain.Scope{ProjectID: pin.ProjectID, ChannelID: pin.ChannelID}
	id, kind := pin.ChannelID, domain.EventChannel
	if pin.DirectChatID != "" {
		if scope != (domain.Scope{}) {
			return domain.ConversationPin{}, domain.Invalid
		}
		id, kind = pin.DirectChatID, domain.EventDirectChat
	} else if pin.ProjectID == "" || pin.ChannelID == "" {
		return domain.ConversationPin{}, domain.Invalid
	}
	if pin.Pinned == nil {
		return domain.ConversationPin{}, domain.Invalid
	}
	return guardedMutation(ctx, s, "set_conversation_pin", domain.LocalUser, id, m, func(tx domain.Transaction) error {
		if kind == domain.EventChannel {
			return requireActiveScope(tx, scope)
		}
		_, err := s.readableDirectChat(tx, id)
		return err
	}, func(tx domain.Transaction, events *[]domain.Event) (domain.ConversationPin, error) {
		changed, err := tx.SetConversationPin(pin)
		if changed {
			emit(events, kind, scope, id)
		}
		return pin, err
	})
}

func (s *Service) OpenPrimaryChat(ctx context.Context, bot domain.ID, m domain.Mutation) (domain.DirectChat, error) {
	var chat domain.DirectChat
	return guardedMutation(ctx, s, "open_primary_chat", domain.LocalUser, bot, m, func(tx domain.Transaction) error {
		id, err := tx.PrimaryChatID(bot)
		if err != nil {
			return err
		}
		if id != "" {
			chat, err = s.readableDirectChat(tx, id)
		}
		return err
	}, func(tx domain.Transaction, events *[]domain.Event) (domain.DirectChat, error) {
		if chat.ID != "" {
			return chat, nil
		}
		return s.createPrimaryChat(tx, events, bot)
	})
}

func (s *Service) createPrimaryChat(tx domain.Transaction, events *[]domain.Event, bot domain.ID) (domain.DirectChat, error) {
	in := domain.DirectChatInput{BotID: bot}
	target, err := s.directTarget(tx, in)
	if err != nil {
		return domain.DirectChat{}, err
	}
	in.Title = target.bot.Name
	chat := newDirectChat(in, target)
	emit(events, domain.EventDirectChat, domain.Scope{}, chat.ID)
	return chat, tx.InsertDirectChat(chat)
}
