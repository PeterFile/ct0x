package platform

import (
	"errors"
	"strings"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
)

func (s *Service) automaticCompaction(tx domain.Transaction, events *[]domain.Event, job run, turn domain.Turn,
	receipt domain.ExecutionReceipt, plan preparedRun) (*sessionCompaction, error) {
	if turn.State != domain.RunSucceeded || turn.AcceptedAt == nil || turn.CancelRequestedAt != nil || usesTaskLocalContext(job.wakeup.Reason) {
		return nil, nil
	}
	if job.session.CompactionState == domain.CompactionCompleted &&
		strings.HasPrefix(job.session.ContextRevision, "compacted:") && receipt.NativeSessionID == job.session.NativeSessionID {
		if sample := sessionWindow(receipt.ContextWindow, job.session.NativeSessionID, plan.request.ContextGeneration); sample != nil {
			err := tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: turn.Scope, ActorID: domain.Platform,
				Type: "session_compaction_observed", EntityType: "session", EntityID: job.session.ID,
				Payload: auditPayload(compactionAudit{RequestID: compactionRequestID(job.session), FirstAfter: sample}), CreatedAt: now()})
			if err != nil {
				return nil, err
			}
		}
	}
	if s.runtime == nil || s.runtime.Err() != nil ||
		contextpack.EvaluateCompaction(receipt.ContextWindow, receipt.NativeSessionID, plan.request.ContextGeneration, nil).State != contextpack.CompactionPressureDue {
		return nil, nil
	}
	if !s.nodeProviderStatus(job.node, job.member.ProviderID).Capabilities.Compact && s.cfg.SummaryGateway == nil {
		return nil, nil
	}
	current, err := tx.Session(turn.Scope, turn.SessionID)
	if err != nil {
		return nil, err
	}
	if current.CompactionState == domain.CompactionRequested || current.NativeSessionID != receipt.NativeSessionID ||
		current.ContextRevision != plan.revision || current.ProviderID != job.member.ProviderID ||
		contextGeneration(current, plan.revision) != plan.request.ContextGeneration {
		return nil, nil
	}
	active, err := checkCompactionSession(tx, current)
	if err != nil {
		if errors.Is(err, domain.Conflict) {
			return nil, nil
		}
		return nil, err
	}
	if err := s.checkRunCapacity(tx, active); err != nil {
		if errors.Is(err, domain.Unavailable) {
			return nil, nil
		}
		return nil, err
	}
	if err := requestCompaction(tx, events, &current, domain.CompactionAutomatic); err != nil {
		return nil, err
	}
	return &sessionCompaction{session: current}, nil
}
