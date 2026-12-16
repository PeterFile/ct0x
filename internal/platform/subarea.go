package platform

import (
	"context"

	"agentworkspace/internal/domain"
)

func turnSubarea(r domain.Reader, t domain.Turn) (domain.ID, error) {
	if t.TaskID != "" {
		return t.TaskID, nil
	}
	message, err := turnTrigger(r, t)
	return message.SubareaID, err
}

func turnTrigger(r domain.Reader, t domain.Turn) (domain.Message, error) {
	delivery, err := r.Delivery(t.Scope, t.DeliveryID)
	if err != nil {
		return domain.Message{}, err
	}
	return r.Message(t.Scope, delivery.MessageID)
}

func emitMessage(events *[]domain.Event, m domain.Message) {
	*events = append(*events, domain.Event{Type: domain.EventMessage, Scope: m.Scope, EntityID: m.ID, SubareaID: m.SubareaID, At: now()})
}

func insertMessage(tx domain.Transaction, events *[]domain.Event, m domain.Message) (domain.Message, error) {
	m, err := tx.InsertMessage(m)
	if err == nil && !m.Background {
		emitMessage(events, m)
	}
	return m, err
}

func recordAnnouncement(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, task, actor domain.ID, source domain.SourceKind, content string) (domain.Message, error) {
	return insertMessage(tx, events, domain.Message{ID: newID(), Scope: scope, TaskID: task, SubareaEntry: task != "" && source == domain.SourcePlatform && actor == domain.Platform, SenderID: actor, SourceKind: source, Content: content, CreatedAt: now()})
}

func (s *Service) publishTurnState(ctx context.Context, t domain.Turn, state domain.RunState) {
	area, err := view(ctx, s, func(r domain.Reader) (domain.ID, error) { return turnSubarea(r, t) })
	if err == nil {
		s.events.PublishLiveActivity(t.Scope, t.ID, t.MemberID, domain.ProviderActivity{State: state, SubareaID: area})
	}
}
