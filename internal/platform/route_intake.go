package platform

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

const (
	messageRouteOperation    = "send_message"
	messageRouteEntity       = "message_route"
	messageRouteReserved     = "chat_route_reserved"
	messageRouteStarted      = "chat_route_started"
	messageRouteProposed     = "chat_route_proposal"
	messageRouteReceipt      = "chat_route_receipt"
	messageRouteSaveDeadline = 5 * time.Second
)

type MessageRouter interface {
	ProposeMessageRoute(context.Context, routeproposal.Request) (routeproposal.Proposal, error)
}

type messageRouteEnvelope struct {
	Scope         domain.Scope
	Input         domain.MessageInput
	Snapshot      routeSnapshot
	PayloadSHA256 string
}

type messageRouteEvaluation struct {
	Proposal *routeproposal.Proposal
	Failure  string
}

type messageRouteFacts struct {
	Scope    domain.Scope               `json:"scope"`
	Proposal *routeproposal.Proposal    `json:"proposal,omitempty"`
	Route    domain.MessageRouteReceipt `json:"route"`
}

type messageRouteState struct {
	Envelope   messageRouteEnvelope
	Started    bool
	Evaluation *messageRouteEvaluation
	Facts      *messageRouteFacts
}

func (s *Service) sendRoutedMessage(ctx context.Context, scope domain.Scope, in domain.MessageInput, m domain.Mutation) (domain.MessageResult, error) {
	var out domain.MessageResult
	record := domain.IdempotencyRecord{Operation: messageRouteOperation, ActorID: domain.LocalUser, ScopeID: scopeID(scope),
		Key: m.Key, PayloadSHA256: m.PayloadSHA256, RecordID: newID(), CreatedAt: now()}
	if !validIdempotency(record) || !validMessageInput(in) {
		return out, domain.Invalid
	}
	prior, err := view(ctx, s, func(r domain.Reader) (*domain.IdempotencyRecord, error) {
		return r.Idempotency(record)
	})
	if err != nil {
		return out, err
	}
	if prior != nil && len(prior.Result) > 0 {
		err := json.Unmarshal(prior.Result, &out)
		return out, err
	}
	release := s.lockMessageRoute(scope)
	defer release()
	if s.messageRouteRecovery.Load() {
		if err := s.recoverMessageRoutesInChannel(ctx, scope); err != nil {
			return out, err
		}
	}
	err = s.update(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
		prior, err := tx.ReserveIdempotency(record)
		if err != nil {
			return err
		}
		if prior != nil {
			record = *prior
			return nil
		}
		if err := requireActiveScope(tx, scope); err != nil {
			return err
		}
		snapshot, err := s.routeSnapshot(tx, scope, in, "")
		if err != nil {
			return err
		}
		envelope := messageRouteEnvelope{Scope: scope, Input: in, Snapshot: snapshot, PayloadSHA256: record.PayloadSHA256}
		return insertMessageRouteEvent(tx, scope, record.RecordID, messageRouteReserved, envelope)
	})
	if err != nil {
		return out, err
	}
	return s.advanceMessageRoute(ctx, scope, record)
}

func (s *Service) lockMessageRoute(scope domain.Scope) func() {
	return s.guardFiles("chat-route:" + string(scope.ProjectID) + ":" + string(scope.ChannelID))
}

func (s *Service) advanceMessageRoute(ctx context.Context, scope domain.Scope, record domain.IdempotencyRecord) (out domain.MessageResult, err error) {
	if len(record.Result) > 0 {
		err := json.Unmarshal(record.Result, &out)
		return out, err
	}
	if record.RecordID == "" {
		return out, domain.PreconditionFailed
	}
	readCtx, stopRead := context.WithTimeout(context.WithoutCancel(ctx), messageRouteSaveDeadline)
	state, err := view(readCtx, s, func(r domain.Reader) (messageRouteState, error) {
		return readMessageRouteState(r, scope, record.RecordID)
	})
	stopRead()
	if err != nil {
		return out, err
	}
	if state.Envelope.PayloadSHA256 != record.PayloadSHA256 || scopeID(state.Envelope.Scope) != record.ScopeID ||
		state.Envelope.Scope.ProjectID != scope.ProjectID || state.Envelope.Scope.ChannelID != scope.ChannelID || state.Facts != nil {
		return out, domain.PreconditionFailed
	}
	evaluation := state.Evaluation
	if evaluation == nil {
		evaluation, err = s.evaluateMessageRoute(ctx, record.RecordID, state)
		if err != nil {
			return out, err
		}
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), messageRouteSaveDeadline)
		defer cancel()
		if err := s.update(saveCtx, func(tx domain.Transaction, _ *[]domain.Event) error {
			return insertMessageRouteEvent(tx, scope, record.RecordID, messageRouteProposed, evaluation)
		}); err != nil {
			return out, err
		}
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), messageRouteSaveDeadline)
	defer cancel()
	return s.finishMessageRoute(saveCtx, record, state.Envelope, *evaluation)
}

func (s *Service) evaluateMessageRoute(ctx context.Context, id domain.ID, state messageRouteState) (*messageRouteEvaluation, error) {
	switch {
	case state.Started:
		return &messageRouteEvaluation{Failure: "上次模型路由的结果未知，这条消息未安排执行"}, nil
	case s.cfg.MessageRouter == nil:
		return &messageRouteEvaluation{Failure: "模型路由暂不可用，这条消息未安排执行"}, nil
	}
	envelope := state.Envelope
	req, err := envelope.Snapshot.modelRequest(envelope.Input.Content)
	if err != nil {
		return &messageRouteEvaluation{Failure: "消息或上下文超出模型路由范围，这条消息未安排执行"}, nil
	}
	err = s.update(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
		current, err := s.routeSnapshot(tx, envelope.Scope, envelope.Input, envelope.Snapshot.ContextBefore)
		if err != nil {
			return err
		}
		if routeIdentity(current) != routeIdentity(envelope.Snapshot) {
			return domain.PreconditionFailed
		}
		return insertMessageRouteEvent(tx, envelope.Scope, id, messageRouteStarted, struct{}{})
	})
	if err != nil {
		if staleMessageRoute(err) {
			return &messageRouteEvaluation{Failure: "消息涉及的范围已变化，这条消息未安排执行"}, nil
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return &messageRouteEvaluation{Failure: "模型路由请求已中断，这条消息未安排执行"}, nil
		}
		return nil, err
	}
	routeCtx, cancel := context.WithTimeout(ctx, routeproposal.ModelTimeout)
	defer cancel()
	proposal, err := s.cfg.MessageRouter.ProposeMessageRoute(routeCtx, req)
	if err == nil {
		err = routeCtx.Err()
	}
	if err == nil && !envelope.Snapshot.containsProposal(proposal, envelope.Input.Content) {
		err = routeproposal.ErrInvalidProposal
	}
	switch {
	case err == nil:
		return &messageRouteEvaluation{Proposal: &proposal}, nil
	case errors.Is(err, context.DeadlineExceeded):
		return &messageRouteEvaluation{Failure: "模型路由超时，这条消息未安排执行"}, nil
	case errors.Is(err, context.Canceled):
		return &messageRouteEvaluation{Failure: "模型路由请求已中断，这条消息未安排执行"}, nil
	case errors.Is(err, routeproposal.ErrInvalidProposal):
		return &messageRouteEvaluation{Failure: "模型未返回有效路由，这条消息未安排执行"}, nil
	default:
		return &messageRouteEvaluation{Failure: "模型路由暂不可用，这条消息未安排执行"}, nil
	}
}

func staleMessageRoute(err error) bool {
	return errors.Is(err, domain.NotFound) || errors.Is(err, domain.Conflict) || errors.Is(err, domain.Forbidden) ||
		errors.Is(err, domain.Invalid) || errors.Is(err, domain.PreconditionFailed)
}

func (s *Service) finishMessageRoute(ctx context.Context, record domain.IdempotencyRecord, envelope messageRouteEnvelope, result messageRouteEvaluation) (out domain.MessageResult, err error) {
	finish := func(result messageRouteEvaluation) error {
		return s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
			current, err := tx.Idempotency(record)
			if err != nil {
				return err
			}
			if current == nil || current.RecordID != record.RecordID {
				return domain.PreconditionFailed
			}
			if len(current.Result) != 0 {
				return json.Unmarshal(current.Result, &out)
			}
			if result.Proposal != nil {
				snap, err := s.routeSnapshot(tx, envelope.Scope, envelope.Input, envelope.Snapshot.ContextBefore)
				if err != nil {
					return err
				}
				if routeIdentity(snap) != routeIdentity(envelope.Snapshot) || !snap.containsProposal(*result.Proposal, envelope.Input.Content) {
					return domain.PreconditionFailed
				}
			}
			out, err = s.commitRoutedMessage(tx, events, envelope, record.RecordID, result)
			if err != nil {
				return err
			}
			record.Result, err = json.Marshal(out)
			if err != nil {
				return err
			}
			return tx.CompleteIdempotency(record)
		})
	}
	err = finish(result)
	if result.Proposal != nil && staleMessageRoute(err) {
		err = finish(messageRouteEvaluation{Failure: "消息涉及的范围已变化，这条消息未安排执行"})
	}
	return out, err
}

func (s *Service) recoverMessageRoutes(ctx context.Context) error {
	for {
		items, err := view(ctx, s, func(r domain.Reader) ([]domain.PendingMessageRoute, error) {
			return r.PendingMessageRoutes(domain.Scope{}, 24)
		})
		if err != nil || len(items) == 0 {
			return err
		}
		for _, item := range items {
			scope := domain.Scope{ProjectID: item.ProjectID, ChannelID: item.ChannelID}
			release := s.lockMessageRoute(scope)
			err := s.recoverMessageRoute(ctx, scope, item.Record)
			release()
			if err != nil {
				return err
			}
		}
	}
}

func (s *Service) recoverMessageRoutesInChannel(ctx context.Context, scope domain.Scope) error {
	for {
		items, err := view(ctx, s, func(r domain.Reader) ([]domain.PendingMessageRoute, error) {
			return r.PendingMessageRoutes(scope, 24)
		})
		if err != nil || len(items) == 0 {
			return err
		}
		for _, item := range items {
			if err := s.recoverMessageRoute(ctx, scope, item.Record); err != nil {
				return err
			}
		}
	}
}

func (s *Service) recoverMessageRoute(ctx context.Context, scope domain.Scope, item domain.IdempotencyRecord) error {
	record, err := view(ctx, s, func(r domain.Reader) (*domain.IdempotencyRecord, error) {
		return r.Idempotency(item)
	})
	if err != nil || record == nil || len(record.Result) > 0 {
		return err
	}
	_, err = s.advanceMessageRoute(ctx, scope, *record)
	return err
}

func insertMessageRouteEvent(tx domain.Transaction, scope domain.Scope, id domain.ID, event string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: scope, ActorID: domain.Platform, Type: event, EntityType: messageRouteEntity, EntityID: id,
		Payload: raw, CreatedAt: now()})
}

func readMessageRouteState(r domain.Reader, scope domain.Scope, id domain.ID) (state messageRouteState, err error) {
	events, err := r.MessageRouteEvents(scope, id)
	if err != nil {
		return state, err
	}
	for i, a := range events {
		if a.ActorID != domain.Platform {
			return state, domain.PreconditionFailed
		}
		switch a.Type {
		case messageRouteReserved:
			if i != 0 {
				return state, domain.PreconditionFailed
			}
			err = json.Unmarshal(a.Payload, &state.Envelope)
		case messageRouteStarted:
			if i != 1 || state.Started {
				return state, domain.PreconditionFailed
			}
			state.Started = true
		case messageRouteProposed:
			if i < 1 || state.Evaluation != nil {
				return state, domain.PreconditionFailed
			}
			err = json.Unmarshal(a.Payload, &state.Evaluation)
			if err == nil && (state.Evaluation == nil || (state.Evaluation.Proposal != nil && !state.Started)) {
				err = domain.PreconditionFailed
			}
		case messageRouteReceipt:
			if state.Evaluation == nil || state.Facts != nil || i != len(events)-1 {
				return state, domain.PreconditionFailed
			}
			err = json.Unmarshal(a.Payload, &state.Facts)
		default:
			return state, domain.PreconditionFailed
		}
		if err != nil {
			return state, err
		}
	}
	if len(events) == 0 {
		return state, domain.NotFound
	}
	return state, nil
}

func messageRouteProposal(r domain.Reader, source domain.Message) (routeproposal.Proposal, bool, error) {
	if source.SourceKind != domain.SourceUser || source.SenderID != domain.LocalUser || source.ThreadID != source.EffectiveThreadID {
		return routeproposal.Proposal{}, false, nil
	}
	state, err := readMessageRouteState(r, source.Scope, source.ID)
	if errors.Is(err, domain.NotFound) {
		return routeproposal.Proposal{}, false, nil
	}
	if err != nil {
		return routeproposal.Proposal{}, false, err
	}
	if state.Facts == nil || state.Facts.Proposal == nil || state.Facts.Scope != source.Scope || state.Facts.Route.Status != domain.MessageRouteResolved {
		return routeproposal.Proposal{}, false, nil
	}
	correction, err := r.MessageRouteCorrectionRevision(source.Scope, source.ID)
	if err != nil || correction > 0 {
		return routeproposal.Proposal{}, false, err
	}
	return *state.Facts.Proposal, true, nil
}

func (snap routeSnapshot) containsProposal(p routeproposal.Proposal, content string) bool {
	switch p.Intent {
	case routeproposal.Discuss, routeproposal.DiscussOnly, routeproposal.RequestWork, routeproposal.BeginWork, routeproposal.AddConstraint, routeproposal.HoldWork, routeproposal.Clarify:
	default:
		return false
	}
	switch p.Topic.Kind {
	case routeproposal.ExistingTopic:
		if p.Topic.NewTitle != "" || !slices.ContainsFunc(snap.Topics, func(t routeTopic) bool { return t.ID == p.Topic.ThreadID }) {
			return false
		}
	case routeproposal.NewTopic:
		if p.Topic.ThreadID != "" || strings.TrimSpace(p.Topic.NewTitle) == "" || len([]rune(p.Topic.NewTitle)) > 120 {
			return false
		}
	case routeproposal.Timeline, routeproposal.UnclearTopic:
		if p.Topic.ThreadID != "" || p.Topic.NewTitle != "" {
			return false
		}
	default:
		return false
	}
	if len(p.Speakers) > 6 || strings.TrimSpace(p.GoalSummary) == "" || len([]rune(p.GoalSummary)) > 400 || len([]rune(p.Clarification)) > 200 ||
		(p.Intent == routeproposal.Clarify) != (strings.TrimSpace(p.Clarification) != "") {
		return false
	}
	if !snap.matchesTaskText(p, content) {
		return false
	}
	for i, c := range p.Speakers {
		if slices.Contains(p.Speakers[:i], c) || !slices.ContainsFunc(snap.Speakers, func(s routeSpeaker) bool { return s.ID == c.ID && s.Kind == c.Kind }) {
			return false
		}
	}
	w := p.Workspace
	switch w.Need {
	case routeproposal.NoWorkspaceNeed, routeproposal.WorkspaceRead, routeproposal.WorkspaceWrite, routeproposal.UnclearNeed:
	default:
		return false
	}
	switch w.Target {
	case routeproposal.CandidateRoot:
		if !slices.ContainsFunc(snap.Roots, func(r routeRoot) bool { return r.ID == w.RootID }) {
			return false
		}
	case routeproposal.NoTarget, routeproposal.CurrentProjectRoot, routeproposal.OutsideRoot, routeproposal.UnclearRoot:
		if w.RootID != "" {
			return false
		}
	default:
		return false
	}
	if (w.Need == routeproposal.NoWorkspaceNeed) != (w.Target == routeproposal.NoTarget) ||
		((w.Need == routeproposal.UnclearNeed || w.Target == routeproposal.UnclearRoot) && p.Intent != routeproposal.Clarify) {
		return false
	}
	switch w.Limit {
	case routeproposal.Unchanged:
		return true
	case routeproposal.ReadOnly:
		return w.Need != routeproposal.WorkspaceWrite
	case routeproposal.NoAccess:
		return w.Need == routeproposal.NoWorkspaceNeed
	default:
		return false
	}
}
