package provider

import (
	"context"
	"strings"
	"sync/atomic"
	"time"

	"agentworkspace/internal/domain"
)

const steerTimeout = 5 * time.Second

type turnSteering struct {
	selection domain.ProviderSelection
	target    atomic.Pointer[domain.SteerTarget]
	requests  chan steerCall
	stopped   chan struct{}
}

type steerCall struct {
	ctx       context.Context
	request   domain.SteerRequest
	receipt   chan domain.SteerReceipt
	reconcile bool
}

func newTurnSteering(binding *executableBinding, req domain.RunRequest, compact bool, transport string) *turnSteering {
	if binding == nil || !binding.capabilities.AppendInput || binding.selection.Transport != transport ||
		!binding.selection.Bound() || compact || req.ClaimToken == "" {
		return nil
	}
	return &turnSteering{selection: binding.selection, requests: make(chan steerCall), stopped: make(chan struct{})}
}

func (s *turnSteering) active() (domain.SteerTarget, bool) {
	if s != nil {
		if target := s.target.Load(); target != nil {
			return *target, true
		}
	}
	return domain.SteerTarget{}, false
}

func (s *turnSteering) submit(ctx context.Context, req domain.SteerRequest, reconcile bool) domain.SteerReceipt {
	unavailable := domain.SteerReceipt{Outcome: domain.SteerRejected}
	if reconcile {
		unavailable.Outcome = domain.SteerUnknown
	}
	target, ok := s.active()
	if ctx.Err() != nil || !ok || target != req.Target || !nativeID.MatchString(string(req.MessageID)) || !reconcile && strings.TrimSpace(req.Text) == "" {
		return unavailable
	}

	ctx, cancel := context.WithTimeout(ctx, steerTimeout)
	defer cancel()
	call := steerCall{ctx: ctx, request: req, receipt: make(chan domain.SteerReceipt, 1), reconcile: reconcile}
	select {
	case <-ctx.Done():
		return unavailable
	case <-s.stopped:
		return unavailable
	case s.requests <- call:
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
