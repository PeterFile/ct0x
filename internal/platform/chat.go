package platform

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

const maxChatMessageBytes = 256 << 10
const maxChatRecipients = 64

func validMessageInput(in domain.MessageInput) bool {
	return validateMessageInput(in) == nil
}

func (s *Service) SendMessage(ctx context.Context, scope domain.Scope, in domain.MessageInput, m domain.Mutation) (domain.MessageResult, error) {
	prompt := s.messagePublicationPrompt(ctx, scope, in)
	sent, err := s.mutateMessage(ctx, scope, in.TeamHostID, m, func(tx domain.Transaction, events *[]domain.Event) (domain.MessageResult, error) {
		if in.TeamHostID != "" {
			if err := checkTeamRecipients(tx, scope, in.RecipientMemberIDs); err != nil {
				return domain.MessageResult{}, err
			}
		}
		if err := bindGroupAddresses(tx, scope, &in); err != nil {
			return domain.MessageResult{}, err
		}
		target, err := messageTaskTarget(tx, scope, &in)
		if err != nil {
			return domain.MessageResult{}, err
		}
		sent, err := sendMessage(tx, events, scope, in, domain.LocalUser, domain.SourceUser)
		if err != nil {
			return sent, err
		}
		for _, id := range in.AttachmentIDs {
			if !strings.Contains(in.Content, domain.AttachmentURL(scope, id)) {
				return sent, domain.Invalid
			}
			if err := tx.BindAttachment(scope, id, sent.Message.ID); err != nil {
				return sent, err
			}
		}
		sent.Message.Route = &domain.MessageRouteReceipt{Status: domain.MessageRoutePending}
		if handled, err := prompt.route(tx, events, &sent, target, in); handled || err != nil {
			return sent, err
		}
		if in.SteerTurnID != "" {
			return sent, s.reserveMessageSteer(tx, sent.Message, in.SteerTurnID)
		}
		if target.ID != "" {
			intent := newMessageDispatch(sent.Message, sent.Message.RecipientMemberIDs)
			intent.RouteKind = "explicit"
			if len(sent.Message.RecipientMemberIDs) > 1 {
				setup, err := s.chatRouteSetup(tx, sent.Message)
				if err != nil {
					return sent, err
				}
				handled, err := s.routeWithoutModel(tx, events, intent, sent.Message, setup)
				if !handled && err == nil {
					return sent, domain.PreconditionFailed
				}
				if err == nil {
					sent.Message, err = tx.Message(scope, sent.Message.ID)
					if err == nil && sent.Message.Route != nil {
						sent.DeliveryOutcomes = sent.Message.Route.DeliveryOutcomes
					}
				}
				return sent, err
			}
			intent.Input.QueueTurnID = target.ID
			sent.Deliveries, err = queueTaskMessage(tx, events, sent.Message, target)
			if err != nil {
				return sent, err
			}
			outcome := domain.RecipientDeliveryOutcome{RecipientMemberID: target.MemberID, Status: domain.DeliveryOutcomeQueued}
			if len(sent.Deliveries) != 0 {
				outcome.DeliveryID = sent.Deliveries[0].ID
			} else {
				intent.RouteKind = "task_continue"
			}
			sent.DeliveryOutcomes = []domain.RecipientDeliveryOutcome{outcome}
			if err := finishMessageRoute(tx, events, intent, sent.Message, nil, domain.MessageRouteResolved, "", sent.Deliveries, outcome); err != nil {
				return sent, err
			}
			sent.Message, err = tx.Message(scope, sent.Message.ID)
			return sent, err
		}
		return sent, saveMessageRoute(tx, sent.Message, sent.Message.RecipientMemberIDs, nil)
	})
	if err == nil {
		if in.SteerTurnID != "" {
			s.signalSteers()
		} else {
			s.signalMessageRoutes()
		}
	}
	return sent, err
}

func (s *Service) RerouteMessage(ctx context.Context, scope domain.Scope, id domain.ID, in domain.RerouteMessageInput, m domain.Mutation) (domain.MessageResult, error) {
	got, err := mutateScope(ctx, s, "reroute_message:"+string(id), domain.LocalUser, scope, m, func(tx domain.Transaction, events *[]domain.Event) (domain.MessageResult, error) {
		var out domain.MessageResult
		source, err := tx.Message(scope, id)
		if err != nil {
			return out, err
		}
		if source.SourceKind != domain.SourceUser || source.SenderID != domain.LocalUser {
			return out, domain.Forbidden
		}
		prior, err := tx.LatestMessageDispatch(scope, id)
		if err != nil {
			return out, err
		}
		if prior.State != "unavailable" {
			return out, domain.Conflict
		}
		if in.FailureID != "" && in.FailureID != "route:"+prior.SourceID {
			return out, domain.Problem{Code: domain.Conflict, Message: "消息已重新安排，请刷新后查看最新投递记录。"}
		}
		if len(in.RecipientMemberIDs) > maxChatRecipients || !validRecipientIDs(in.RecipientMemberIDs) {
			return out, domain.Invalid
		}
		item := domain.DeadLetterItem{ID: "route:" + prior.SourceID, RecipientMemberIDs: in.RecipientMemberIDs}
		rows, err := tx.DeadLetters(scope, domain.DeadLetterQuery{MessageID: id, State: domain.DeadLetterOpen}, []domain.ID{item.ID})
		if err != nil {
			return out, err
		}
		if len(rows.Items) != 1 {
			return out, domain.Problem{Code: domain.Conflict, Message: "本次投递已处理，请刷新消息查看最新状态。"}
		}
		receipt, err := s.resolveDeadLetter(tx, events, &rows.Items[0], domain.DeadLetterReplay, item)
		if err != nil {
			return out, err
		}
		if receipt.Status != domain.DeadLetterReplayed {
			return out, domain.Problem{Code: domain.Conflict, Message: receipt.Detail}
		}
		source.Route = &domain.MessageRouteReceipt{Status: domain.MessageRoutePending}
		out.Message, out.Deliveries = source, []domain.Delivery{}
		return out, nil
	})
	if err == nil {
		s.signalMessageRoutes()
	}
	return got, err
}

func validRecipientIDs(ids []domain.ID) bool {
	for _, id := range ids {
		if id == "" || len(id) > 256 || strings.TrimSpace(string(id)) != string(id) || !utf8.ValidString(string(id)) {
			return false
		}
	}
	return true
}

func validateMessageInput(in domain.MessageInput) error {
	if !utf8.ValidString(in.Content) {
		return domain.Problem{Code: domain.Invalid, Message: "参数 content 必须是有效的 UTF-8 字符串"}
	}
	if strings.TrimSpace(in.Content) == "" {
		return domain.Problem{Code: domain.Invalid, Message: "参数 content 不能为空"}
	}
	if len(in.Content) > maxChatMessageBytes {
		return domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf("参数 content 超过 %d UTF-8 字节上限（当前 %d 字节），请精简消息内容", maxChatMessageBytes, len(in.Content))}
	}
	if len(in.RecipientMemberIDs) > maxChatRecipients {
		return domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf("参数 recipient_member_ids 最多指定 %d 位成员（当前 %d 位）", maxChatRecipients, len(in.RecipientMemberIDs))}
	}
	if len(in.AttachmentIDs) > 64 {
		return domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf("参数 attachment_ids 最多包含 64 个附件（当前 %d 个）", len(in.AttachmentIDs))}
	}
	if !validRecipientIDs(in.RecipientMemberIDs) {
		return domain.Problem{Code: domain.Invalid, Message: "参数 recipient_member_ids 包含空值、前后空白或超过 256 字节的成员 ID"}
	}
	return nil
}

func sendMessage(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, in domain.MessageInput, actor domain.ID, kind domain.SourceKind) (domain.MessageResult, error) {
	out := domain.MessageResult{Deliveries: []domain.Delivery{}}
	if err := validateMessageInput(in); err != nil {
		return out, err
	}
	quote, err := loadRouteQuote(tx, scope, in.ReplyToMessageID)
	if err != nil {
		return out, err
	}
	for _, id := range []domain.ID{in.SubareaID, in.TaskID} {
		if id != "" {
			if _, err := tx.Task(scope, id); err != nil {
				return out, err
			}
		}
	}
	m := quotedMessage(scope, actor, kind, in.Content, quote)
	m.RecipientMemberIDs = discussionRecipients(in.RecipientMemberIDs)
	m.TaskID, m.SubareaID = in.TaskID, in.SubareaID
	if len(in.References) != 0 {
		if kind != domain.SourceUser || in.SteerTurnID != "" || len(in.References) > 16 {
			return out, domain.Invalid
		}
		m.References, err = messageReferences(tx, scope, in.References)
		if err != nil {
			return out, err
		}
	}
	m.WorkHold = kind == domain.SourceUser && explicitWorkHold(in.Content)
	out.Message, err = insertMessage(tx, events, m)
	return out, err
}

func recordReply(tx domain.Transaction, events *[]domain.Event, t domain.Turn, subarea domain.ID, text string, replyTo domain.ID) (domain.Message, error) {
	quote, err := loadRouteQuote(tx, t.Scope, replyTo)
	if err != nil {
		return domain.Message{}, err
	}
	m := quotedMessage(t.Scope, t.MemberID, domain.SourceMember, text, quote)
	m.SubareaID, m.TaskID = subarea, t.TaskID
	return insertMessage(tx, events, m)
}

func quotedMessage(scope domain.Scope, actor domain.ID, kind domain.SourceKind, text string, quote domain.Message) domain.Message {
	excerpt := []rune(quote.Content)
	return domain.Message{ID: newID(), Scope: scope, SenderID: actor, SourceKind: kind, Content: text, ReplyToMessageID: quote.ID,
		QuoteExcerpt: string(excerpt[:min(len(excerpt), 240)]), QuotedSourceKind: quote.SourceKind, CreatedAt: now()}
}

func newMessageDispatch(m domain.Message, recipients []domain.ID) domain.DispatchIntent {
	return domain.DispatchIntent{
		Sequence: m.Sequence, SourceID: newID(), MessageID: m.ID, Scope: m.Scope, State: "pending", CreatedAt: now(),
		Input: &domain.MessageInput{
			Content: m.Content, ReplyToMessageID: m.ReplyToMessageID, RecipientMemberIDs: recipients, TaskID: m.TaskID, SubareaID: m.SubareaID,
		},
	}
}

func saveMessageRoute(tx domain.Transaction, m domain.Message, recipients []domain.ID, prior *domain.DispatchIntent) error {
	intent := newMessageDispatch(m, recipients)
	if len(recipients) == 0 && m.TaskID == "" && m.SubareaID == "" {
		if prior != nil && prior.RouteKind == "explicit" && len(prior.Input.RecipientMemberIDs) == 0 {
			intent.RouteKind, intent.MemberID = prior.RouteKind, prior.MemberID
		} else if audience := independentRequest(m); audience != noIndependentRequest {
			ids, err := independentRecipients(tx, m.Scope, audience)
			if err != nil {
				return err
			}
			intent.Input.RecipientMemberIDs = ids
		} else if err := bindNamedQuestion(tx, &intent); err != nil {
			return err
		}
	}
	return tx.SaveDispatch(intent)
}

func queueChatMessage(tx domain.Transaction, events *[]domain.Event, m domain.Message, recipient domain.ID) error {
	_, err := enqueue(tx, events, m, recipient, domain.Wakeup{Reason: "message"})
	return err
}

func enqueue(tx domain.Transaction, events *[]domain.Event, m domain.Message, member domain.ID, w domain.Wakeup) (domain.Delivery, error) {
	d := domain.Delivery{ID: newID(), Scope: m.Scope, MessageID: m.ID, RecipientMemberID: member, TaskInput: w.Reason == "task_input", State: domain.DeliveryQueued, CreatedAt: now()}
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

func constraintSlot(mode domain.WorkConstraintMode) int {
	if mode == domain.AppendWorkConstraint {
		return 4
	}
	return 1
}

func staleMessageRoute(err error) bool {
	return errors.Is(err, domain.NotFound) || errors.Is(err, domain.Conflict) || errors.Is(err, domain.Forbidden) ||
		errors.Is(err, domain.Invalid) || errors.Is(err, domain.PreconditionFailed)
}
