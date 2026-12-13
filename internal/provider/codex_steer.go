package provider

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"agentworkspace/internal/domain"
)

const codexSteerTimeout = 5 * time.Second

type codexSteering struct {
	selection domain.ProviderSelection
	target    atomic.Pointer[domain.SteerTarget]
	requests  chan codexSteerCall
	stopped   chan struct{}
}

type codexSteerCall struct {
	ctx       context.Context
	request   domain.SteerRequest
	receipt   chan domain.SteerReceipt
	reconcile bool
}

func newCodexSteering(binding *executableBinding, req domain.RunRequest, compact bool) *codexSteering {
	if binding == nil || !binding.codexSteer || binding.selection.Transport != "app-server" ||
		!binding.selection.Bound() || !req.OrdinaryKernel ||
		compact || req.SingleUse || req.ClaimToken == "" {
		return nil
	}
	return &codexSteering{selection: binding.selection, requests: make(chan codexSteerCall), stopped: make(chan struct{})}
}

func probeCodexSteer(c *codexProtocol) bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	frame, err := c.callResponse("turn/steer", map[string]any{
		"threadId": "00000000-0000-4000-8000-000000000001", "input": []any{},
	}, nil)
	var failure struct {
		Code    int
		Message string
	}
	return err == nil && len(frame.Result) == 0 && json.Unmarshal(frame.Error, &failure) == nil &&
		failure.Code == -32600 && failure.Message == "Invalid request: missing field `expectedTurnId`"
}

func (p *Provider) codexSteerRun(id domain.ID, claimToken string) *codexSteering {
	p.runMu.Lock()
	defer p.runMu.Unlock()
	run := p.codexRuns[id]
	if p.closed || run == nil || run.idle != nil || run.retired || run.cancelled ||
		run.claim != sha256.Sum256([]byte(claimToken)) {
		return nil
	}
	return run.steering
}

func (p *Provider) ActiveSteerTarget(sessionID domain.ID, claimToken string) (domain.SteerTarget, bool) {
	if steering := p.codexSteerRun(sessionID, claimToken); steering != nil {
		if target := steering.target.Load(); target != nil {
			return *target, true
		}
	}
	return domain.SteerTarget{}, false
}

func (p *Provider) Steer(ctx context.Context, req domain.SteerRequest) domain.SteerReceipt {
	if strings.TrimSpace(req.Text) == "" {
		return domain.SteerReceipt{Outcome: domain.SteerRejected}
	}
	return p.requestCodexSteer(ctx, req, false)
}

func (p *Provider) ReconcileSteer(ctx context.Context, req domain.SteerRequest) domain.SteerReceipt {
	if req.ClaimToken == "" || req.SessionID == "" || !nativeID.MatchString(string(req.MessageID)) ||
		!nativeID.MatchString(req.Target.NativeSessionID) || !nativeID.MatchString(req.Target.NativeTurnID) {
		return domain.SteerReceipt{Outcome: domain.SteerUnknown}
	}
	if active, ok := p.ActiveSteerTarget(req.SessionID, req.ClaimToken); ok {
		if active != req.Target {
			return domain.SteerReceipt{Outcome: domain.SteerUnknown}
		}
		if receipt := p.requestCodexSteer(ctx, req, true); receipt.Outcome == domain.SteerAccepted {
			return receipt
		}
	}
	ctx, cancel := context.WithTimeout(ctx, codexSteerTimeout)
	defer cancel()
	return p.reconcileColdCodexSteer(ctx, req)
}

func (p *Provider) requestCodexSteer(ctx context.Context, req domain.SteerRequest, reconcile bool) domain.SteerReceipt {
	unavailable := domain.SteerReceipt{Outcome: domain.SteerRejected}
	if reconcile {
		unavailable.Outcome = domain.SteerUnknown
	}
	if !nativeID.MatchString(string(req.MessageID)) {
		return unavailable
	}
	steering := p.codexSteerRun(req.SessionID, req.ClaimToken)
	if steering == nil {
		return unavailable
	}
	target := steering.target.Load()
	if target == nil || *target != req.Target {
		return unavailable
	}

	ctx, cancel := context.WithTimeout(ctx, codexSteerTimeout)
	defer cancel()
	call := codexSteerCall{ctx: ctx, request: req, receipt: make(chan domain.SteerReceipt, 1), reconcile: reconcile}
	select {
	case <-ctx.Done():
		return unavailable
	case <-steering.stopped:
		return unavailable
	case steering.requests <- call:
	}

	select {
	case receipt := <-call.receipt:
		return receipt
	case <-ctx.Done():
		select {
		case receipt := <-call.receipt:
			return receipt
		default:
			return domain.SteerReceipt{Outcome: domain.SteerUnknown}
		}
	}
}

func (r *Registry) ActiveSteerTarget(sessionID domain.ID, claimToken string) (domain.SteerTarget, bool) {
	if provider, ok := r.base.(domain.SteerProvider); ok {
		return provider.ActiveSteerTarget(sessionID, claimToken)
	}
	return domain.SteerTarget{}, false
}

func (r *Registry) Steer(ctx context.Context, req domain.SteerRequest) domain.SteerReceipt {
	if provider, ok := r.base.(domain.SteerProvider); ok {
		return provider.Steer(ctx, req)
	}
	return domain.SteerReceipt{Outcome: domain.SteerRejected}
}

func (r *Registry) ReconcileSteer(ctx context.Context, req domain.SteerRequest) domain.SteerReceipt {
	if provider, ok := r.base.(domain.SteerReconciler); ok {
		return provider.ReconcileSteer(ctx, req)
	}
	return domain.SteerReceipt{Outcome: domain.SteerUnknown}
}

func (call codexSteerCall) rpc() (string, map[string]any) {
	req := call.request
	if call.reconcile {
		return "thread/items/list", codexSteerHistoryParams(req.Target, "")
	}
	return "turn/steer", map[string]any{
		"threadId": req.Target.NativeSessionID, "expectedTurnId": req.Target.NativeTurnID,
		"clientUserMessageId": req.MessageID, "input": codexTextInput(req.Text),
	}
}

func (call codexSteerCall) receive(frame codexFrame) domain.SteerReceipt {
	if call.reconcile {
		if count, next, ok := countCodexSteerItems(frame, call.request); ok && next == "" && count == 1 {
			return domain.SteerReceipt{Outcome: domain.SteerAccepted, NativeTurnID: call.request.Target.NativeTurnID}
		}
		return domain.SteerReceipt{Outcome: domain.SteerUnknown}
	}
	return codexSteerReceipt(frame, call.request.Target.NativeTurnID)
}

func (c *codexProtocol) observeTurn(t *codexTurnEvents, open domain.OpenQuestion) error {
	var question codexQuestion
	defer question.close()
	s := c.steering
	var call codexSteerCall
	var wait <-chan struct{}
	defer func() {
		if wait != nil {
			call.receipt <- domain.SteerReceipt{Outcome: domain.SteerUnknown}
		}
	}()
	for t.terminal == nil || wait != nil {
		if t.terminal != nil {
			s.target.Store(nil)
		}
		var requests <-chan codexSteerCall
		if s != nil && t.terminal == nil && wait == nil {
			requests = s.requests
		}
		var raw json.RawMessage
		var ok bool
		select {
		case <-question.prompt.Ready:
			select {
			case raw, ok = <-c.w.incoming:
			default:
				if err := question.reply(c); err != nil {
					return err
				}
				continue
			}
		case next := <-requests:
			if next.ctx.Err() != nil {
				outcome := domain.SteerRejected
				if next.reconcile {
					outcome = domain.SteerUnknown
				}
				next.receipt <- domain.SteerReceipt{Outcome: outcome}
				continue
			}
			call, wait = next, next.ctx.Done()
			c.id++
			method, params := next.rpc()
			request := map[string]any{"id": c.id, "method": method, "params": params}
			if err := c.w.send(request); err != nil {
				return err
			}
			continue
		case <-wait:
			call.receipt <- domain.SteerReceipt{Outcome: domain.SteerUnknown}
			wait = nil
			continue
		case <-c.w.ctx.Done():
			if t.terminal == nil {
				return c.w.ctx.Err()
			}
			return nil
		case raw, ok = <-c.w.incoming:
		}
		if !ok {
			if t.terminal == nil {
				return protocolError
			}
			return nil
		}
		var frame codexFrame
		if json.Unmarshal(raw, &frame) != nil {
			return protocolError
		}
		if wait != nil && frame.Method == "" && frame.matchesID(c.id) {
			call.receipt <- call.receive(frame)
			wait = nil
			continue
		}
		if frame.ID != nil && frame.Method != "" {
			if err := question.requestFrame(c, t, frame, open); err != nil {
				return err
			}
			continue
		}
		if err := t.consume(frame); err != nil {
			return err
		}
		if err := question.observe(c, t, frame); err != nil {
			return err
		}
	}
	return nil
}

func codexSteerReceipt(frame codexFrame, expected string) domain.SteerReceipt {
	unknown := domain.SteerReceipt{Outcome: domain.SteerUnknown}
	if len(frame.Error) == 0 {
		var result struct{ TurnID string }
		if json.Unmarshal(frame.Result, &result) == nil && result.TurnID == expected {
			return domain.SteerReceipt{Outcome: domain.SteerAccepted, NativeTurnID: result.TurnID}
		}
		return unknown
	}
	if len(frame.Result) == 0 {
		var failure struct {
			Code    int
			Message string
		}
		if json.Unmarshal(frame.Error, &failure) == nil && failure.Code == -32600 &&
			(failure.Message == "no active turn to steer" ||
				strings.HasPrefix(failure.Message, "expected active turn id `"+expected+"` but found `")) {
			return domain.SteerReceipt{Outcome: domain.SteerRejected}
		}
	}
	return unknown
}

func codexSteerHistoryParams(target domain.SteerTarget, cursor string) map[string]any {
	params := map[string]any{"threadId": target.NativeSessionID, "turnId": target.NativeTurnID, "limit": 100}
	if cursor != "" {
		params["cursor"] = cursor
	}
	return params
}

func countCodexSteerItems(frame codexFrame, request domain.SteerRequest) (int, string, bool) {
	var page struct {
		Data []struct {
			TurnID string
			Item   struct{ Type, ClientID string }
		}
		NextCursor string
	}
	if (len(frame.Error) != 0 && string(frame.Error) != "null") ||
		json.Unmarshal(frame.Result, &page) != nil || page.Data == nil {
		return 0, "", false
	}
	matches := 0
	for _, entry := range page.Data {
		if entry.TurnID != request.Target.NativeTurnID {
			return 0, "", false
		}
		if entry.Item.Type == "userMessage" && entry.Item.ClientID == string(request.MessageID) {
			matches++
		}
	}
	return matches, page.NextCursor, true
}
