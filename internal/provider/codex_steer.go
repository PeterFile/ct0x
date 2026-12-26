package provider

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"runtime"
	"strings"

	"agentworkspace/internal/domain"
)

func newCodexSteering(binding *executableBinding, req domain.RunRequest, compact bool) *turnSteering {
	return newTurnSteering(binding, req, compact, "app-server")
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

func (p *codexDriver) codexSteerRun(id domain.ID, claimToken string) *turnSteering {
	p.runMu.Lock()
	defer p.runMu.Unlock()
	run := p.codexRuns[id]
	if p.closed || run == nil || run.retired || cancelRequested(run.interrupt) ||
		run.claim != sha256.Sum256([]byte(claimToken)) {
		return nil
	}
	return run.steering
}

func (p *codexDriver) ActiveSteerTarget(sessionID domain.ID, claimToken string) (domain.SteerTarget, bool) {
	return p.codexSteerRun(sessionID, claimToken).active()
}

func (p *codexDriver) Steer(ctx context.Context, req domain.SteerRequest) domain.SteerReceipt {
	return p.codexSteerRun(req.SessionID, req.ClaimToken).submit(ctx, req, false)
}

func (p *codexDriver) ReconcileSteer(ctx context.Context, req domain.SteerRequest) domain.SteerReceipt {
	if req.ClaimToken == "" || req.SessionID == "" || !nativeID.MatchString(string(req.MessageID)) ||
		!nativeID.MatchString(req.Target.NativeSessionID) || !nativeID.MatchString(req.Target.NativeTurnID) {
		return domain.SteerReceipt{Outcome: domain.SteerUnknown}
	}
	if active, ok := p.ActiveSteerTarget(req.SessionID, req.ClaimToken); ok {
		if active != req.Target {
			return domain.SteerReceipt{Outcome: domain.SteerUnknown}
		}
		if receipt := p.codexSteerRun(req.SessionID, req.ClaimToken).submit(ctx, req, true); receipt.Outcome == domain.SteerAccepted {
			return receipt
		}
	}
	ctx, cancel := context.WithTimeout(ctx, steerTimeout)
	defer cancel()
	return p.reconcileColdCodexSteer(ctx, req)
}

func (call steerCall) codexRPC() (string, map[string]any) {
	req := call.request
	if call.reconcile {
		return "thread/items/list", codexSteerHistoryParams(req.Target, "")
	}
	return "turn/steer", map[string]any{
		"threadId": req.Target.NativeSessionID, "expectedTurnId": req.Target.NativeTurnID,
		"clientUserMessageId": req.MessageID, "input": codexTextInput(req.Text),
	}
}

func (call steerCall) codexReceipt(frame codexFrame) domain.SteerReceipt {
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
	if c.endTurn != nil {
		defer c.endTurn()
		c.endTurn = nil
	}
	s := c.steering
	interrupt := c.interrupt
	var call steerCall
	var steerID int
	var wait <-chan struct{}
	defer func() {
		if wait != nil {
			call.receipt <- domain.SteerReceipt{Outcome: domain.SteerUnknown}
		}
	}()
	for t.terminal == nil || wait != nil {
		if t.terminal != nil {
			if cancelRequested(c.interrupt) {
				return nil
			}
			s.target.Store(nil)
		}
		var requests <-chan steerCall
		if s != nil && t.terminal == nil && wait == nil {
			requests = s.requests
		}
		var raw json.RawMessage
		var ok bool
		select {
		case <-interrupt:
			interrupt = nil
			if t.terminal != nil {
				return nil
			}
			question.prompt.Ready = nil
			c.id++
			params := map[string]string{"threadId": t.thread, "turnId": t.turn}
			if err := c.w.send(map[string]any{"id": c.id, "method": "turn/interrupt", "params": params}); err != nil {
				return err
			}
			continue
		case <-question.prompt.Ready:
			if cancelRequested(c.interrupt) {
				question.prompt.Ready = nil
				continue
			}
			select {
			case raw, ok = <-c.w.incoming:
			default:
				if err := question.reply(c); err != nil {
					return err
				}
				continue
			}
		case next := <-requests:
			if next.ctx.Err() != nil || cancelRequested(c.interrupt) {
				outcome := domain.SteerRejected
				if next.reconcile {
					outcome = domain.SteerUnknown
				}
				next.receipt <- domain.SteerReceipt{Outcome: outcome}
				continue
			}
			call, wait = next, next.ctx.Done()
			c.id++
			steerID = c.id
			method, params := next.codexRPC()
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
				return protocolEOF{}
			}
			return nil
		}
		var frame codexFrame
		if json.Unmarshal(raw, &frame) != nil {
			return protocolError
		}
		if wait != nil && frame.Method == "" && frame.matchesID(steerID) {
			call.receipt <- call.codexReceipt(frame)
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
		if cancelRequested(c.interrupt) {
			continue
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
