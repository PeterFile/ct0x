package platform

import (
	"errors"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
)

func (s *Service) automaticCompaction(tx domain.Transaction, events *[]domain.Event, job run, turn domain.Turn,
	receipt domain.ExecutionReceipt, plan preparedRun) (*sessionCompaction, error) {
	if s.runtime == nil || s.runtime.Err() != nil || turn.State != domain.RunSucceeded ||
		turn.AcceptedAt == nil || turn.CancelRequestedAt != nil || usesTaskLocalContext(job.wakeup.Reason) ||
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
	if err := requestCompaction(tx, events, &current); err != nil {
		return nil, err
	}
	return &sessionCompaction{session: current}, nil
}
