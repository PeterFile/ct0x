package platform

import (
	"context"
	"sync"

	"agentworkspace/internal/domain"
)

type turnRunner func(context.Context, domain.RunRequest, func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error)

type turnEvents struct {
	mu     sync.Mutex
	closed bool
}

func (t *turnEvents) execute(ctx context.Context, cancel context.CancelFunc, run turnRunner, req domain.RunRequest, accept func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	defer cancel()
	if err := ctx.Err(); err != nil {
		return domain.ExecutionReceipt{State: domain.RunNotStarted}, err
	}
	if open := req.OpenQuestion; open != nil {
		req.OpenQuestion = func(call context.Context, q domain.NativeQuestion) (domain.NativePrompt, error) {
			t.mu.Lock()
			defer t.mu.Unlock()
			if t.closed || ctx.Err() != nil {
				return domain.NativePrompt{}, domain.PreconditionFailed
			}
			return open(call, q)
		}
	}
	var rejected error
	receipt, err := run(ctx, req, func(e domain.ProviderEvent) error {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.closed {
			return domain.PreconditionFailed
		}
		rejected = accept(e)
		if rejected != nil {
			t.closed = true
			cancel()
		}
		return rejected
	})
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
	if rejected != nil {
		if err == nil {
			err = rejected
		}
		if receipt.State == domain.RunSucceeded {
			receipt.State, receipt.Text = domain.RunUnknown, ""
		}
	}
	return receipt, err
}
