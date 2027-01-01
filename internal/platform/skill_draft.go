package platform

import (
	"context"
	"strings"

	"agentworkspace/internal/domain"
)

func (s *Service) DraftSkill(ctx context.Context, in domain.SkillDraftRequest, m domain.Mutation) (domain.SkillDraftJob, error) {
	var empty domain.SkillDraftJob
	in.Title = strings.TrimSpace(in.Title)
	in.Description = strings.TrimSpace(in.Description)
	if in.BotID == "" || in.BotVersion.IsZero() || in.Title == "" || !validDirectTitle(in.Title) ||
		validateMessageInput(domain.MessageInput{Content: in.Description}) != nil || publicBotText(in.Description) != in.Description {
		return empty, domain.Invalid
	}
	return mutate(ctx, s, "draft_skill", domain.LocalUser, in.BotID, m, func(tx domain.Transaction, events *[]domain.Event) (domain.SkillDraftJob, error) {
		input := domain.DirectChatInput{BotID: in.BotID, Title: in.Title}
		target, err := s.newDirectTarget(tx, input)
		if err != nil {
			return empty, err
		}
		if !target.bot.UpdatedAt.Equal(in.BotVersion) {
			return empty, domain.PreconditionFailed
		}
		chat := newDirectChat(input, target)
		turn := newID()
		if _, err := s.admitDirectMessage(ctx, tx, chat, turn, false); err != nil {
			return empty, err
		}
		if err := tx.InsertDirectChat(chat); err != nil {
			return empty, err
		}
		msg := quotedMessage(domain.Scope{}, domain.LocalUser, domain.SourceUser, in.Description, domain.Message{})
		msg.DirectChatID = chat.ID
		msg, err = tx.InsertDirectMessage(msg)
		if err != nil {
			return empty, err
		}
		if err := tx.EnqueueDirectTurn(turn, msg); err != nil {
			return empty, err
		}
		if err := tx.RecordDirectInput(turn, domain.DirectLocalInput, ""); err != nil {
			return empty, err
		}
		if err := tx.RecordSkillDraft(turn, in.BotVersion); err != nil {
			return empty, err
		}
		emit(events, domain.EventDirectChat, domain.Scope{}, chat.ID)
		return domain.SkillDraftJob{ChatID: chat.ID, TurnID: turn, BotID: in.BotID}, nil
	})
}
