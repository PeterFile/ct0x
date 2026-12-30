package platform

import (
	"context"
	"slices"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/remote"
)

func checkinAt(d domain.Decision) time.Time {
	delay := 15 * time.Minute
	if d.ExpiresAt != nil {
		delay = min(delay, d.ExpiresAt.Sub(d.CreatedAt)/2)
	}
	return d.CreatedAt.Add(delay)
}

func (s *Service) checkinActionable(r domain.Reader, d domain.Decision, at time.Time) bool {
	if d.Status != domain.DecisionOpen || d.NativeReplyState != "" || d.AnswerID != "" ||
		d.SourceMessageID == "" || d.ExpiresAt != nil && !d.ExpiresAt.After(at) {
		return false
	}
	if d.DirectChatID != "" {
		_, err := s.activeDirectQuestion(r, d)
		return err == nil
	}
	if d.Question.Action == domain.NativeReply {
		return d.Kind == domain.GeneralDecision && s.activeNativeQuestion(r, d) == nil
	}
	member, turn := d.AuthorMemberID, d.AuthorTurnID
	if member == domain.LocalUser || member == domain.Platform {
		return turn == ""
	}
	if d.Kind == domain.GeneralDecision && d.TaskID == "" && d.OwnerMemberID != "" && d.OwnerMemberID != member {
		report, err := r.CurrentDecisionReport(d.ID, d.OwnerMemberID)
		if err != nil || report.TurnID == "" || report.SourceMessageID == "" {
			return false
		}
		source, err := r.Message(d.Scope, report.SourceMessageID)
		if err != nil || source.SenderID != d.OwnerMemberID || source.SourceKind != domain.SourceMember || source.SubareaID != d.SubareaID {
			return false
		}
		member, turn = d.OwnerMemberID, report.TurnID
	}
	if member != "" {
		m, err := r.Member(d.Scope, member)
		if err != nil || m.Status != domain.MemberActive {
			return false
		}
	}
	if turn != "" {
		t, err := r.Turn(turn)
		if err != nil || t.Scope != d.Scope || t.MemberID != member ||
			(t.State != domain.RunRunning && t.State != domain.RunSucceeded) || t.CancelRequestedAt != nil {
			return false
		}
	}
	return true
}

func (s *Service) checkinChat(r domain.Reader, bot domain.Bot) domain.ID {
	id, err := r.PrimaryChatID(bot.ID)
	if err != nil || id == "" {
		return ""
	}
	chat, err := s.directChat(r, id)
	if err != nil || chat.WorkspaceID != bot.WorkspaceID || chat.BotID != bot.ID || chat.Branch != nil || chat.ProjectID != "" {
		return ""
	}
	active, err := r.DirectActivity(chat.ID)
	if err != nil || active.State != "" && active.State != domain.RunSucceeded {
		return ""
	}
	return chat.ID
}

func (s *Service) botCheckins(r domain.Reader, bot domain.ID, at time.Time) (domain.BotCheckins, error) {
	out := domain.BotCheckins{BotID: bot, Items: []domain.BotCheckin{}}
	primary, err := r.PrimaryBot()
	if err != nil {
		return out, err
	}
	if primary.ID != bot {
		return out, domain.PreconditionFailed
	}
	welcome := domain.BotCheckinKey{Kind: "welcome", ID: primary.WorkspaceID, Version: 1}
	if ok, err := r.BotCheckinPending(welcome); err != nil {
		return out, err
	} else if ok {
		out.Items = append(out.Items, domain.BotCheckin{BotCheckinKey: welcome, At: primary.CreatedAt})
	}
	next := func(target time.Time) {
		ms := max(1, target.Sub(at).Milliseconds())
		if out.NextMS == 0 || ms < out.NextMS {
			out.NextMS = ms
		}
	}
	q := domain.PageQuery{Limit: 100}
	for {
		page, err := r.PendingDecisions(domain.Scope{}, q)
		if err != nil {
			return out, err
		}
		for _, d := range page.Items {
			key := domain.BotCheckinKey{Kind: "channel", ID: d.ID, Version: d.Version}
			if d.DirectChatID != "" {
				key.Kind = "direct"
			}
			ok, err := r.BotCheckinPending(key)
			if err != nil {
				return out, err
			}
			if !ok || !s.checkinActionable(r, d, at) {
				continue
			}
			due := checkinAt(d)
			if due.After(at) {
				next(due)
				continue
			}
			out.Items = append(out.Items, domain.BotCheckin{BotCheckinKey: key, At: due})
			if d.ExpiresAt != nil {
				next(*d.ExpiresAt)
			}
		}
		if page.NextCursor == "" {
			if len(out.Items) > 0 {
				out.ChatID = s.checkinChat(r, primary)
			}
			return out, nil
		}
		q.Before = page.NextCursor
	}
}

func (s *Service) BotCheckins(ctx context.Context, bot domain.ID) (domain.BotCheckins, error) {
	if remote.DeviceID(ctx) != "" {
		return domain.BotCheckins{}, domain.Forbidden
	}
	return view(ctx, s, func(r domain.Reader) (domain.BotCheckins, error) {
		return s.botCheckins(r, bot, now())
	})
}

func (s *Service) DismissBotCheckin(ctx context.Context, bot domain.ID, key domain.BotCheckinKey, m domain.Mutation) (domain.BotCheckinKey, error) {
	if remote.DeviceID(ctx) != "" {
		return domain.BotCheckinKey{}, domain.Forbidden
	}
	if key.ID == "" || key.Version < 1 || !slices.Contains([]string{"welcome", "direct", "channel"}, key.Kind) {
		return domain.BotCheckinKey{}, domain.Invalid
	}
	return mutate(ctx, s, "dismiss_bot_checkin", domain.LocalUser, bot, m, func(tx domain.Transaction, events *[]domain.Event) (domain.BotCheckinKey, error) {
		current, err := s.botCheckins(tx, bot, now())
		if err != nil {
			return domain.BotCheckinKey{}, err
		}
		if !slices.ContainsFunc(current.Items, func(item domain.BotCheckin) bool { return item.BotCheckinKey == key }) {
			return domain.BotCheckinKey{}, domain.PreconditionFailed
		}
		if err := tx.DismissBotCheckin(key); err != nil {
			return domain.BotCheckinKey{}, err
		}
		emit(events, domain.EventBot, domain.Scope{}, bot)
		return key, nil
	})
}
