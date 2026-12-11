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
	target   atomic.Pointer[domain.SteerTarget]
	requests chan codexSteerCall
	stopped  chan struct{}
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
	return &codexSteering{requests: make(chan codexSteerCall), stopped: make(chan struct{})}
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
	return p.requestCodexSteer(ctx, req, true)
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
		return "thread/read", map[string]any{"threadId": req.Target.NativeSessionID, "includeTurns": true}
	}
	return "turn/steer", map[string]any{
		"threadId": req.Target.NativeSessionID, "expectedTurnId": req.Target.NativeTurnID,
		"clientUserMessageId": req.MessageID, "input": codexTextInput(req.Text),
	}
}

func (call codexSteerCall) receive(frame codexFrame) domain.SteerReceipt {
	if call.reconcile {
		return codexSteerHistoryReceipt(frame, call.request)
	}
	return codexSteerReceipt(frame, call.request.Target.NativeTurnID)
}

func (c *codexProtocol) observeSteerableTurn(t *codexTurnEvents) error {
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
		if t.terminal == nil && wait == nil {
			requests = s.requests
		}
		select {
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
		case <-wait:
			call.receipt <- domain.SteerReceipt{Outcome: domain.SteerUnknown}
			wait = nil
		case <-c.w.ctx.Done():
			if t.terminal == nil {
				return c.w.ctx.Err()
			}
			return nil
		case raw, ok := <-c.w.incoming:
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
			if wait != nil && frame.Method == "" && frame.ID != nil && *frame.ID == c.id {
				call.receipt <- call.receive(frame)
				wait = nil
				continue
			}
			if err := c.consumeTurnFrame(t, frame); err != nil {
				return err
			}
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

func codexSteerHistoryReceipt(frame codexFrame, request domain.SteerRequest) domain.SteerReceipt {
	unknown := domain.SteerReceipt{Outcome: domain.SteerUnknown}
	var snapshot struct {
		Thread struct {
			ID    string
			Turns []struct {
				ID    string
				Items []struct{ Type, ClientID string }
			}
		}
	}
	if len(frame.Error) != 0 || json.Unmarshal(frame.Result, &snapshot) != nil ||
		snapshot.Thread.ID != request.Target.NativeSessionID {
		return unknown
	}
	matches := 0
	for _, turn := range snapshot.Thread.Turns {
		for _, item := range turn.Items {
			if item.Type != "userMessage" || item.ClientID != string(request.MessageID) {
				continue
			}
			if turn.ID != request.Target.NativeTurnID {
				return unknown
			}
			matches++
		}
	}
	if matches != 1 {
		return unknown
	}
	return domain.SteerReceipt{Outcome: domain.SteerAccepted, NativeTurnID: request.Target.NativeTurnID}
}
