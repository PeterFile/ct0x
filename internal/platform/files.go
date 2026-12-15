package platform

import "agentworkspace/internal/domain"

func auditTurnRead(tx domain.Transaction, events *[]domain.Event, id domain.ExecutionIdentity, kind string, evidence any) error {
	event := domain.AuditEvent{ID: newID(), Scope: id.Scope, ActorID: id.MemberID, Type: kind, EntityType: "turn", EntityID: id.TurnID,
		Payload: auditPayload(evidence), CreatedAt: now()}
	if err := tx.InsertAudit(event); err != nil {
		return err
	}
	emit(events, domain.EventTurn, id.Scope, id.TurnID)
	return nil
}
