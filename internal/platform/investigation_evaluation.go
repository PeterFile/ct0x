package platform

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

type InvestigationClassifier interface {
	AssessInvestigation(context.Context, routeproposal.InvestigationRequest) (string, error)
}

const (
	investigationEntity   = "investigation_evaluation"
	investigationReserved = "investigation_reserved"
	investigationStarted  = "investigation_started"
	investigationResolved = "investigation_resolved"
)

type investigationEvaluation struct {
	Snapshot string
	Outcome  string
	Proposal *routeproposal.InvestigationProposal
}

type investigationState struct {
	snapshot   string
	started    bool
	evaluation *investigationEvaluation
}

func reserveInvestigation(tx domain.Transaction, turn domain.Turn, source domain.Message, in domain.ToolCreateTaskInput) (domain.MessageResult, error) {
	var out domain.MessageResult
	if source.TaskID != "" || in.GrantID != "" {
		return out, domain.Forbidden
	}
	published, err := tx.RunPublishedMessage(turn, source.ID)
	if err != nil {
		return out, err
	}
	if !published {
		return out, domain.Forbidden
	}
	ready, err := inspectInvestigation(tx, turn, source)
	if err != nil {
		return out, err
	}
	if ready == nil {
		return out, domain.Problem{Code: domain.Forbidden, Message: "当前报告没有可用的只读调查预授权"}
	}
	out.Message = source
	state, err := readInvestigationState(tx, source.Scope, source.ID)
	if err != nil || state.snapshot != "" {
		return out, err
	}
	intent := domain.DispatchIntent{Sequence: source.Sequence, SourceID: source.ID, MessageID: source.ID, Scope: source.Scope,
		State: "pending", CreatedAt: source.CreatedAt,
		Investigation: &domain.InvestigationDispatch{TurnID: turn.ID, PolicyID: ready.policy.ID, Condition: domain.InvestigationUnclassified}}
	if err := saveInvestigationEvent(tx, intent, investigationReserved, ready.snapshot); err != nil {
		return out, err
	}
	return out, tx.SaveDispatch(intent)
}

func saveInvestigationEvent(tx domain.Transaction, intent domain.DispatchIntent, event string, value any) error {
	return tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: intent.Scope, ActorID: domain.Platform,
		Type: event, EntityType: investigationEntity, EntityID: intent.MessageID, Payload: auditPayload(value), CreatedAt: now()})
}

func readInvestigationState(r domain.Reader, scope domain.Scope, id domain.ID) (investigationState, error) {
	var state investigationState
	items, err := r.InvestigationEvents(scope, id)
	if err != nil {
		return state, err
	}
	for _, item := range items {
		if item.ActorID != domain.Platform {
			return investigationState{}, domain.PreconditionFailed
		}
		switch item.Type {
		case investigationReserved:
			if state.snapshot != "" || json.Unmarshal(item.Payload, &state.snapshot) != nil || state.snapshot == "" {
				return investigationState{}, domain.PreconditionFailed
			}
		case investigationStarted:
			if state.snapshot == "" || state.started {
				return investigationState{}, domain.PreconditionFailed
			}
			state.started = true
		case investigationResolved:
			var evaluation investigationEvaluation
			if !state.started || state.evaluation != nil || json.Unmarshal(item.Payload, &evaluation) != nil || evaluation.Snapshot != state.snapshot {
				return investigationState{}, domain.PreconditionFailed
			}
			state.evaluation = &evaluation
		default:
			return investigationState{}, domain.PreconditionFailed
		}
	}
	return state, nil
}

func (s *Service) scheduleInvestigationEvaluation(ctx context.Context, intent domain.DispatchIntent) {
	if s.investigationActive.Load() {
		return
	}
	running, err := view(ctx, s, func(r domain.Reader) (bool, error) {
		turn, err := r.Turn(intent.Investigation.TurnID)
		return investigationSourceRunning(turn), err
	})
	if err != nil && !errors.Is(err, domain.NotFound) {
		if ctx.Err() == nil {
			slog.Warn("只读调查来源轮次读取失败", "message_id", intent.MessageID, "error", err)
		}
		return
	}
	if running || !s.investigationActive.CompareAndSwap(false, true) {
		return
	}
	s.wg.Go(func() {
		defer s.investigationActive.Store(false)
		if err := s.assessInvestigation(ctx, intent); err != nil && ctx.Err() == nil {
			slog.Warn("只读调查判断未完成", "message_id", intent.MessageID, "error", err)
		}
	})
}

func investigationSourceRunning(turn domain.Turn) bool {
	return turn.CancelRequestedAt == nil && (turn.State == domain.RunStarting || turn.State == domain.RunRunning)
}

func supersedeInvestigation(tx domain.Transaction, intent domain.DispatchIntent) error {
	intent.State = "superseded"
	at := now()
	intent.CompletedAt = &at
	return tx.SaveDispatch(intent)
}

func (s *Service) beginInvestigationAssessment(ctx context.Context, intent domain.DispatchIntent) (*investigationReady, error) {
	var prepared *investigationReady
	err := s.update(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
		state, err := readInvestigationState(tx, intent.Scope, intent.MessageID)
		if err != nil {
			return err
		}
		if state.evaluation != nil {
			return nil
		}
		if state.started {
			evaluation := investigationEvaluation{Snapshot: state.snapshot, Outcome: "unknown"}
			if err := saveInvestigationEvent(tx, intent, investigationResolved, evaluation); err != nil {
				return err
			}
			return supersedeInvestigation(tx, intent)
		}
		if state.snapshot == "" || s.cfg.InvestigationClassifier == nil {
			return supersedeInvestigation(tx, intent)
		}
		if err := requireActiveScope(tx, intent.Scope); err != nil {
			if errors.Is(err, domain.PreconditionFailed) || errors.Is(err, domain.NotFound) {
				return supersedeInvestigation(tx, intent)
			}
			return err
		}
		source, err := tx.Message(intent.Scope, intent.MessageID)
		if errors.Is(err, domain.NotFound) {
			return supersedeInvestigation(tx, intent)
		}
		if err != nil {
			return err
		}
		turn, err := tx.Turn(intent.Investigation.TurnID)
		if errors.Is(err, domain.NotFound) {
			return supersedeInvestigation(tx, intent)
		}
		if err != nil {
			return err
		}
		if investigationSourceRunning(turn) {
			return nil
		}
		current, err := inspectInvestigation(tx, turn, source)
		if err != nil {
			return err
		}
		if turn.State != domain.RunSucceeded || current == nil || current.policy.ID != intent.Investigation.PolicyID || current.snapshot != state.snapshot {
			return supersedeInvestigation(tx, intent)
		}
		if err := saveInvestigationEvent(tx, intent, investigationStarted, struct{}{}); err != nil {
			return err
		}
		prepared = current
		return nil
	})
	return prepared, err
}

func (s *Service) assessInvestigation(ctx context.Context, intent domain.DispatchIntent) error {
	prepared, err := s.beginInvestigationAssessment(ctx, intent)
	if err != nil || prepared == nil {
		return err
	}
	call, cancel := context.WithTimeout(ctx, routeproposal.ModelTimeout)
	output, modelErr := s.cfg.InvestigationClassifier.AssessInvestigation(call, prepared.request)
	if modelErr == nil {
		modelErr = call.Err()
	}
	cancel()

	evaluation := investigationEvaluation{Snapshot: prepared.snapshot, Outcome: "unknown"}
	if modelErr == nil {
		proposal, err := prepared.request.Decode(strings.NewReader(output))
		switch {
		case err != nil:
			evaluation.Outcome = "invalid"
		case proposal == nil:
			evaluation.Outcome = "no_investigation"
		default:
			evaluation.Proposal, evaluation.Outcome = proposal, "classified"
		}
	}

	save, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	return s.update(save, func(tx domain.Transaction, _ *[]domain.Event) error {
		if err := saveInvestigationEvent(tx, intent, investigationResolved, evaluation); err != nil {
			return err
		}
		if evaluation.Outcome != "classified" {
			return supersedeInvestigation(tx, intent)
		}
		return tx.BindInvestigationCondition(intent, evaluation.Proposal.Condition)
	})
}
