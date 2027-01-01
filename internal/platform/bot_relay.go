package platform

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/remote"
)

func (s *Service) proposeRelay(ctx context.Context, tx domain.Transaction, events *[]domain.Event, c domain.DirectChat, m domain.Message) error {
	tasks, err := relayRoster(tx, c, m)
	if err != nil {
		return err
	}
	proposal := quotedMessage(m.Scope, domain.Platform, domain.SourcePlatform, relayProposal, m)
	proposal.DirectChatID = c.ID
	p := domain.BotRelay{ID: m.ID, ChatID: c.ID, SenderID: c.BotID, ProposalID: proposal.ID, CreatedAt: m.CreatedAt, Intent: relayIntent(m.Content), Work: relayWorkKey(tasks), Tasks: tasks, State: "pending"}
	p.Grant, err = s.relayGrant(ctx, tx, c, p, m, true)
	if err != nil {
		return err
	}
	if _, err = tx.InsertDirectMessage(proposal); err != nil {
		return err
	}
	if err = tx.InsertBotRelay(p); err != nil {
		return err
	}
	emit(events, domain.EventDirectChat, domain.Scope{}, c.ID)
	return nil
}

func (s *Service) relayOrigin(ctx context.Context, r domain.Reader, chat, id domain.ID) (domain.DirectChat, domain.BotRelay, error) {
	var p domain.BotRelay
	if remote.DeviceID(ctx) != "" || id == "" || chat == "" {
		return domain.DirectChat{}, p, domain.Forbidden
	}
	c, err := s.directChat(r, chat)
	if err != nil {
		return c, p, err
	}
	if c.Branch != nil {
		return c, p, domain.Forbidden
	}
	p, err = r.BotRelay(chat, id)
	if err == nil && (p.ID != id || p.ChatID != c.ID || p.SenderID != c.BotID) {
		err = domain.PreconditionFailed
	}
	return c, p, err
}

func (s *Service) BotRelay(ctx context.Context, chat, id domain.ID) (domain.RelayPreview, error) {
	return view(ctx, s, func(r domain.Reader) (domain.RelayPreview, error) {
		c, p, err := s.relayOrigin(ctx, r, chat, id)
		if err != nil {
			return domain.RelayPreview{}, err
		}
		v := domain.RelayPreview{ID: id, ChatID: chat, State: p.State}
		if err := s.checkRelay(ctx, r, c, p); err != nil {
			v.Blocked = true
			v.Reason = staleRelay.Message
			return v, nil
		}
		for i, task := range p.Tasks {
			step := domain.RelayStep{RelayTask: task, State: "waiting"}
			if i < len(p.Dispatches) {
				d := p.Dispatches[i]
				h, err := relayDispatch(r, c, p, i)
				if err != nil {
					return domain.RelayPreview{}, err
				}
				step.State = d.State
				if p.State == "unknown" && d.State == "unknown" && h.State == domain.HandoffUnknown {
					v.DeliveryChatID = h.DeliveryChatID
				}
			}
			v.Steps = append(v.Steps, step)
		}
		return v, nil
	})
}

func (s *Service) DecideBotRelay(ctx context.Context, chat, id domain.ID, input domain.HandoffDecision, m domain.Mutation) (domain.RelayReceipt, error) {
	if input.Action != "confirm" && input.Action != "dismiss" {
		return domain.RelayReceipt{}, domain.Invalid
	}
	var source domain.DirectChat
	var plan domain.BotRelay
	var stop domain.ID
	result, err := guardedMutation(ctx, s, "decide_bot_relay", domain.LocalUser, id, m, func(tx domain.Transaction) error {
		var err error
		source, plan, err = s.relayOrigin(ctx, tx, chat, id)
		return err
	}, func(tx domain.Transaction, events *[]domain.Event) (domain.RelayReceipt, error) {
		var v domain.RelayReceipt
		state := "running"
		switch {
		case plan.State == "pending" && input.Action == "confirm":
			if err := s.checkRelay(ctx, tx, source, plan); err != nil {
				return v, err
			}
		case plan.State == "pending" && input.Action == "dismiss":
			state = "dismissed"
		case plan.State == "running" && input.Action == "dismiss":
			state = "stopping"
			h, err := relayDispatch(tx, source, plan, len(plan.Dispatches)-1)
			if err != nil {
				return v, err
			}
			stop = h.TurnID
		default:
			return v, domain.RelayDecisionConflict
		}
		if err := tx.AdvanceBotRelay(id, plan.State, state); err != nil {
			return v, err
		}
		if state == "running" {
			for _, task := range plan.Tasks {
				active, err := tx.OpenHandoff(source.ID, task.RecipientID, task.Content)
				if err != nil {
					return v, err
				}
				if active {
					return v, staleRelay
				}
			}
			if err := s.enqueueRelay(ctx, tx, events, source, plan); err != nil {
				return v, err
			}
		}
		emit(events, domain.EventDirectChat, domain.Scope{}, chat)
		return domain.RelayReceipt{ID: id, State: state}, nil
	})
	if err == nil && stop != "" {
		if cancel, ok := s.relayStops.Load(stop); ok {
			cancel.(context.CancelFunc)()
		}
	}
	return result, err
}

func (s *Service) enqueueRelay(ctx context.Context, tx domain.Transaction, events *[]domain.Event, c domain.DirectChat, p domain.BotRelay) error {
	pos := len(p.Dispatches)
	if pos >= len(p.Tasks) {
		return domain.PreconditionFailed
	}
	task := p.Tasks[pos]
	active, err := tx.OpenHandoff(c.ID, task.RecipientID, task.Content)
	if err != nil {
		return err
	}
	if active {
		if pos == 0 {
			return domain.Conflict
		}
		return tx.AdvanceBotRelay(p.ID, "running", "failed")
	}
	in := relayChatInput(c, task)
	target, err := s.newDirectTarget(tx, in)
	if err != nil {
		return err
	}
	delivery := newDirectChat(in, target)
	if _, err := s.admitDirectMessage(ctx, tx, delivery, p.ID, false); err != nil {
		if errors.Is(err, domain.Conflict) {
			if pos == 0 {
				return staleRelay
			}
			return tx.AdvanceBotRelay(p.ID, "running", "failed")
		}
		return err
	}
	delivery.Handoff = true
	parts := []directBotPart{{Text: "已将接力任务交给 "}, {Text: task.RecipientName, BotID: task.RecipientID}}
	notice := quotedMessage(domain.Scope{ProjectID: c.ProjectID}, domain.Platform, domain.SourcePlatform, parts[0].Text+parts[1].Text, domain.Message{})
	notice.DirectChatID = c.ID
	if _, err := tx.InsertDirectMessage(notice); err != nil {
		return err
	}
	if err := recordDirectBotParts(tx, notice, parts...); err != nil {
		return err
	}
	h := relayStepHandoff(c, notice.ID, task)
	h.Grant = p.Grant
	if err := tx.InsertBotHandoff(h); err != nil {
		return err
	}
	if err := queueHandoffTurn(tx, events, c, delivery, h); err != nil {
		return err
	}
	return tx.BeginRelayDispatch(p.ID, pos+1, domain.RelayDispatch{ProgressID: h.ID, RecipientID: h.RecipientID})
}

func relayDispatch(r domain.Reader, c domain.DirectChat, p domain.BotRelay, i int) (domain.BotHandoff, error) {
	if i < 0 || i >= len(p.Tasks) || i >= len(p.Dispatches) {
		return domain.BotHandoff{}, domain.PreconditionFailed
	}
	d, task := p.Dispatches[i], p.Tasks[i]
	h, err := r.BotHandoff(c.ID, d.ProgressID)
	if err != nil {
		return h, err
	}
	if h.ID != d.ProgressID || h.SenderID != p.SenderID || h.RecipientID != d.RecipientID || h.RecipientID != task.RecipientID ||
		h.RecipientName != task.RecipientName || h.Content != task.Content || h.Grant != p.Grant || h.DeliveryChatID == "" || h.TurnID == "" {
		return h, staleRelay
	}
	delivery, err := r.DirectChat(h.DeliveryChatID)
	if err != nil {
		return h, err
	}
	if !delivery.Handoff || delivery.ReadOnly || delivery.BotID != h.RecipientID || delivery.NodeID != c.NodeID ||
		delivery.WorkspaceID != c.WorkspaceID || delivery.ProjectID != c.ProjectID || delivery.OwnerID != c.OwnerID {
		return h, staleRelay
	}
	return h, nil
}

func mayRequestRelay(text string) bool {
	body := strings.TrimRight(strings.TrimSpace(text), "。.")
	return relayPlanPrefix.MatchString(body) || !strings.HasPrefix(body, "写入") && relayTopic.MatchString(body) || relayFollows(body, relayStepBreak.Split(body, 5))
}

func (s *Service) BotRelayReceipt(ctx context.Context, chat, id domain.ID, input domain.HandoffDecision, m domain.Mutation) (domain.RelayReceipt, error) {
	record := localMutation("decide_bot_relay", id, m)
	if !validIdempotency(record) || input.Action != "confirm" && input.Action != "dismiss" {
		return domain.RelayReceipt{}, domain.Invalid
	}
	return view(ctx, s, func(r domain.Reader) (domain.RelayReceipt, error) {
		var out domain.RelayReceipt
		_, plan, err := s.relayOrigin(ctx, r, chat, id)
		if err != nil {
			return out, err
		}
		prior, err := r.Idempotency(record)
		if err != nil {
			return out, err
		}
		if prior == nil || len(prior.Result) == 0 {
			return out, domain.NotFound
		}
		if json.Unmarshal(prior.Result, &out) != nil || out.ID != plan.ID || plan.State == "pending" ||
			input.Action == "confirm" && out.State != "running" ||
			input.Action == "dismiss" && out.State != "stopping" && out.State != "dismissed" {
			return domain.RelayReceipt{}, domain.PreconditionFailed
		}
		return out, nil
	})
}
