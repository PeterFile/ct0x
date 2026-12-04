package platform

import (
	"context"
	"errors"
	"slices"
	"strings"

	"agentworkspace/internal/coordination"
	"agentworkspace/internal/domain"
)

func (s *Service) CorrectThread(ctx context.Context, scope domain.Scope, in domain.ThreadCorrectionInput, m domain.Mutation) (domain.ThreadCorrection, error) {
	return mutate(ctx, s, "correct_thread", domain.LocalUser, scopeID(scope), m, func(tx domain.Transaction, events *[]domain.Event) (domain.ThreadCorrection, error) {
		target, err := tx.Message(scope, in.MessageID)
		if err != nil {
			return domain.ThreadCorrection{}, err
		}
		channel := domain.Scope{ProjectID: scope.ProjectID, ChannelID: scope.ChannelID}
		destination, err := threadScope(tx, channel, in.ThreadID)
		if err != nil || in.ThreadID == "" {
			if err == nil {
				err = domain.Invalid
			}
			return domain.ThreadCorrection{}, err
		}
		content := strings.TrimSpace(in.Reason)
		if content == "" {
			content = "修正话题归属"
		}
		command, err := tx.InsertMessage(domain.Message{ID: newID(), Scope: destination, SenderID: domain.LocalUser, SourceKind: domain.SourcePolicy, Content: content, CreatedAt: now()})
		if err != nil {
			return domain.ThreadCorrection{}, err
		}
		c, err := tx.InsertCorrection(domain.ThreadCorrection{ProjectID: scope.ProjectID, ChannelID: scope.ChannelID, ThreadCorrectionInput: in, CreatedAt: command.CreatedAt}, command.ID)
		if err != nil {
			return c, err
		}
		affected := []domain.ID{destination.ThreadID}
		if target.EffectiveThreadID != destination.ThreadID {
			affected = append(affected, target.EffectiveThreadID)
		}
		for _, thread := range affected {
			ts := destination
			ts.ThreadID = thread
			for q := (domain.PageQuery{Limit: 100}); ; {
				page, err := tx.Sessions(ts, q)
				if err != nil {
					return c, err
				}
				for _, session := range page.Items {
					session.ContextRevision, session.UpdatedAt = "corrected:"+string(command.ID), now()
					if err := tx.SaveSession(session); err != nil {
						return c, err
					}
				}
				if page.NextCursor == "" {
					break
				}
				q.Before = page.NextCursor
			}
		}
		emit(events, domain.EventMessage, destination, command.ID)
		emit(events, domain.EventThread, destination, target.ID)
		if target.EffectiveThreadID != destination.ThreadID {
			previous := destination
			previous.ThreadID = target.EffectiveThreadID
			emit(events, domain.EventThread, previous, target.ID)
			if err := withdrawCorrectedAuthorizations(tx, events, previous, target.ID, c.CreatedAt); err != nil {
				return c, err
			}
		}
		return c, nil
	})
}

func (s *Service) SendMessage(ctx context.Context, scope domain.Scope, in domain.MessageInput, m domain.Mutation) (domain.MessageResult, error) {
	return mutate(ctx, s, "send_message", domain.LocalUser, scopeID(scope), m, func(tx domain.Transaction, events *[]domain.Event) (domain.MessageResult, error) {
		return sendMessage(tx, events, scope, in, domain.LocalUser, domain.SourceUser)
	})
}

func sendMessage(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, in domain.MessageInput, actor domain.ID, kind domain.SourceKind) (domain.MessageResult, error) {
	out := domain.MessageResult{Deliveries: []domain.Delivery{}}
	if strings.TrimSpace(in.Content) == "" || (in.Routing != "" && in.Routing != domain.RouteDefault && in.Routing != domain.RoutePublic && in.Routing != domain.RouteDirect) {
		return out, domain.Invalid
	}
	var quote domain.Message
	var err error
	if in.ReplyToMessageID != "" {
		quote, err = tx.Message(scope, in.ReplyToMessageID)
		if err != nil {
			return out, err
		}
	}
	if kind == domain.SourceUser {
		scope, err = topicForMessage(tx, scope, in, quote)
	} else {
		scope, err = threadScope(tx, scope, in.ThreadID)
	}
	if err != nil {
		return out, err
	}
	recipients := slices.Clone(in.RecipientMemberIDs)
	if in.Routing == domain.RoutePublic {
		recipients = nil
	}
	if len(recipients) == 0 && kind == domain.SourceUser && in.Routing != domain.RoutePublic && quote.SourceKind == domain.SourceMember {
		member, err := tx.Member(scope, quote.SenderID)
		if err == nil && member.Status == domain.MemberActive {
			recipients = append(recipients, member.ID)
		}
		if err != nil && !errors.Is(err, domain.NotFound) {
			return out, err
		}
	}
	if in.Routing == domain.RouteDirect && len(recipients) == 0 {
		return out, domain.Invalid
	}
	if kind == domain.SourceMember && quote.SourceKind == domain.SourceMember {
		sources := []domain.Message{quote}
		if _, err := sanitizePreparationMessages(tx, scope, sources); err != nil {
			return out, err
		}
		quote = sources[0]
	}
	text := []rune(quote.Content)
	if len(text) > 240 {
		text = text[:240]
	}
	var intent coordination.ParsedIntent
	if kind == domain.SourceUser {
		intent = coordination.ParseIntent(in.Content)
	}
	action := intent.Action
	out.Message, err = tx.InsertMessage(domain.Message{ID: newID(), Scope: scope, SenderID: actor, SourceKind: kind, Content: in.Content,
		ReplyToMessageID: quote.ID, QuoteExcerpt: string(text), QuotedSourceKind: quote.SourceKind, CreatedAt: now(),
		WorkHold: kind == domain.SourceUser && actor == domain.LocalUser && intent.WorkHold})
	if err != nil {
		return out, err
	}
	emit(events, domain.EventMessage, scope, out.Message.ID)
	if kind == domain.SourceUser && in.Routing != domain.RoutePublic {
		switch action {
		case coordination.HoldWork:
			if len(in.RecipientMemberIDs) == 0 {
				return out, nil
			}
		case coordination.RequestWork, coordination.BeginWork:
			decision, task, err := admitChat(tx, events, out.Message, recipients, action == coordination.BeginWork)
			out.Decision, out.Task = decision, task
			if err != nil || task != nil || decision != nil {
				return out, err
			}
		case coordination.AddConstraint:
			tasks, err := tx.ThreadTasks(scope)
			if err != nil {
				return out, err
			}
			var eligible []domain.ID
			for _, t := range tasks {
				if (t.Status == domain.TaskOpen || t.Status == domain.TaskSubmitted) && t.AssigneeMemberID != "" &&
					(len(recipients) == 0 || slices.Contains(recipients, t.AssigneeMemberID)) {
					eligible = append(eligible, t.ID)
				}
			}
			if len(eligible) == 1 {
				_, err := addWorkInput(tx, events, scope, eligible[0], domain.WorkInput{Content: in.Content, Constraint: in.Content}, out.Message)
				return out, err
			}
		}
	}
	if kind == domain.SourceUser && scope.ThreadID != "" && (action != coordination.HoldWork || in.Routing == domain.RoutePublic) {
		if err := recordThreadStatement(tx, events, out.Message, intent.Constraint); err != nil {
			return out, err
		}
	}
	if kind == domain.SourceUser {
		handled, err := beginUserDiscussion(tx, events, &out, recipients)
		if handled || err != nil {
			return out, err
		}
	}
	seen := make(map[domain.ID]struct{})
	for _, id := range recipients {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		member, err := tx.Member(scope, id)
		if err != nil {
			return out, err
		}
		if member.Status != domain.MemberActive || member.TaskID != "" {
			return out, domain.Conflict
		}
		d, err := enqueue(tx, events, out.Message, id, domain.Wakeup{Reason: "message"})
		if err != nil {
			return out, err
		}
		out.Deliveries = append(out.Deliveries, d)
	}
	if kind != domain.SourceUser || in.Routing == domain.RoutePublic {
		return out, nil
	}

	if len(recipients) == 0 && out.Task == nil {
		err = tx.SaveDispatch(domain.DispatchIntent{Sequence: out.Message.Sequence, SourceID: out.Message.ID, MessageID: out.Message.ID,
			Scope: scope, State: "pending", CreatedAt: out.Message.CreatedAt})
	}
	return out, err
}

func enqueue(tx domain.Transaction, events *[]domain.Event, m domain.Message, member domain.ID, w domain.Wakeup) (domain.Delivery, error) {
	d := domain.Delivery{ID: newID(), Scope: m.Scope, MessageID: m.ID, RecipientMemberID: member, State: domain.DeliveryQueued, CreatedAt: now()}
	if err := tx.InsertDelivery(d); err != nil {
		return d, err
	}
	w.ID, w.Scope, w.DeliveryID, w.MemberID, w.State, w.CreatedAt, w.UpdatedAt = newID(), m.Scope, d.ID, member, domain.WakeupPending, d.CreatedAt, d.CreatedAt
	if err := tx.SaveWakeup(w); err != nil {
		return d, err
	}
	emit(events, domain.EventDelivery, m.Scope, d.ID)
	return d, nil
}

func constraintSlot(mode coordination.ConstraintMode) int {
	if mode == coordination.AppendConstraint {
		return 4
	}
	return 1
}

func recordThreadStatement(tx domain.Transaction, events *[]domain.Event, m domain.Message, constraint coordination.ConstraintMode) error {
	if len(m.Content) > 1024 {
		if constraint != coordination.NotConstraint {
			return domain.Problem{Code: domain.Invalid, Message: "约束超过 1024 字节"}
		}
		return nil
	}
	var kind domain.ThreadFactKind
	var slot int
	text := strings.TrimSpace(m.Content)
	switch {
	case constraint != coordination.NotConstraint:
		kind, slot = domain.ThreadConstraint, constraintSlot(constraint)
	case strings.HasPrefix(text, "目标："):
		kind, slot = domain.ThreadGoal, 0
	case strings.HasPrefix(text, "决定："), strings.HasPrefix(text, "确认："):
		kind, slot = domain.ThreadDecision, 2
	case strings.HasPrefix(text, "计划："):
		kind, slot = domain.ThreadPlan, 3
	default:
		return nil
	}
	err := tx.InsertThreadFact(domain.ThreadFact{Scope: m.Scope, Revision: 1, Kind: kind, Content: m.Content, SourceMessageID: m.ID,
		SourceSequence: m.Sequence, ConfirmedAt: m.CreatedAt, Slot: slot})
	emit(events, domain.EventThread, m.Scope, m.ID)
	return err
}
