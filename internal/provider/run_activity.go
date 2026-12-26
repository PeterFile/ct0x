package provider

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"agentworkspace/internal/domain"
)

const runIdleTimeout = 15 * time.Minute

type runWatch struct {
	mu                sync.Mutex
	cancel            context.CancelFunc
	timer             *time.Timer
	idle              time.Duration
	lastProgress      time.Time
	deadline          time.Time
	expired           domain.RunInterruption
	started, accepted bool
	receipt           domain.LivePhase
	questions         int
	tools             map[string][sha256.Size]byte
	recent            [64][sha256.Size]byte
	next, repeats     int
}

func (w *runWatch) refresh() {
	w.lastProgress = time.Now()
	w.repeats = 0
	w.schedule()
}

func (w *runWatch) schedule() {
	if w.questions > 0 || w.expired != "" || w.deadline.IsZero() {
		return
	}
	wait := w.idle
	if len(w.tools) > 0 || w.receipt == domain.LiveAwaitingReceipt {
		wait *= 2
	}
	next := w.lastProgress.Add(wait)
	if remaining := time.Until(next); remaining > 0 {
		w.deadline = next
		w.timer.Reset(remaining)
	}
}

func (w *runWatch) expire() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.questions > 0 || w.deadline.IsZero() || w.expired != "" || time.Now().Before(w.deadline) {
		return
	}
	switch {
	case w.repeats >= 3:
		w.expired = domain.RunRepeatedActivity
	case len(w.tools) > 0:
		w.expired = domain.RunToolTimeout
	case w.receipt == domain.LiveAwaitingReceipt:
		w.expired = domain.RunReceiptTimeout
	default:
		w.expired = domain.RunIdleTimeout
	}
	w.cancel()
}

func (w *runWatch) progress(digest [sha256.Size]byte) bool {
	for _, prior := range w.recent {
		if prior == digest {
			w.repeats++
			return false
		}
	}
	w.recent[w.next] = digest
	w.next = (w.next + 1) % len(w.recent)
	return true
}

func (w *runWatch) observe(e domain.ProviderEvent) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if e.Process != nil && e.Process.PID > 1 && !w.started {
		w.started = true
		w.refresh()
	}
	if e.AcceptedAt != nil && !e.AcceptedAt.IsZero() && !w.accepted {
		w.accepted = true
		w.refresh()
	}
	a := e.Activity
	if a == nil {
		return
	}
	if a.Phase == domain.LiveAwaitingReceipt && w.receipt == "" || a.Phase == domain.LiveCheckingReceipt && w.receipt == domain.LiveAwaitingReceipt {
		w.receipt = a.Phase
		w.refresh()
	}
	if a.Tool != nil {
		w.observeTool(a.Tool)
		return
	}
	var text string
	switch a.Phase {
	case domain.LiveThinking:
		text = a.PhaseSummary
	case domain.LiveResponding, "":
		text = a.Text
	}
	text = strings.TrimSpace(text)
	if strings.ContainsFunc(text, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) && w.progress(sha256.Sum256([]byte(text))) {
		w.refresh()
	}
}

func (w *runWatch) observeTool(t *domain.ProviderToolActivity) {
	if t.Key == "" || len(t.Key) > 256 {
		return
	}
	action := strings.Join([]string{string(t.State), string(t.Kind), string(t.Operation), t.Name, t.Summary, t.Detail}, "\x00")
	digest := sha256.Sum256([]byte(action))
	hadTools := len(w.tools) > 0
	switch t.State {
	case domain.LiveToolRunning:
		previous, running := w.tools[t.Key]
		if running && (previous == digest || t.Detail == "" && t.Summary == "") || !running && len(w.tools) >= 512 {
			return
		}
		w.tools[t.Key] = digest
	case domain.LiveToolSucceeded, domain.LiveToolFailed:
		delete(w.tools, t.Key)
	default:
		return
	}
	if w.progress(digest) {
		w.refresh()
	} else if hadTools != (len(w.tools) > 0) && w.deadline.After(time.Now()) {
		w.schedule()
	}
}

func (w *runWatch) observeQuestions(run context.Context, open domain.OpenQuestion) domain.OpenQuestion {
	return func(ctx context.Context, q domain.NativeQuestion) (domain.NativePrompt, error) {
		p, err := open(ctx, q)
		if err != nil || p.Ready == nil {
			return p, err
		}
		w.mu.Lock()
		w.questions++
		w.timer.Stop()
		w.mu.Unlock()
		ready, closed := make(chan struct{}), make(chan struct{})
		resume := sync.OnceFunc(func() {
			close(closed)
			w.mu.Lock()
			defer w.mu.Unlock()
			w.questions--
			w.refresh()
		})
		original, closePrompt := p.Ready, p.Close
		go func() {
			select {
			case <-original:
				resume()
				close(ready)
			case <-run.Done():
				resume()
			case <-closed:
			}
		}()
		p.Ready = ready
		p.Close = func() {
			resume()
			if closePrompt != nil {
				closePrompt()
			}
		}
		return p, nil
	}
}

type driverRun func(context.Context, domain.RunRequest, func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error)

func (d *registeredDriver) run(ctx context.Context, req domain.RunRequest, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	if _, adapter := d.driver.(interface {
		runAdapter(context.Context, domain.RunRequest, func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error)
	}); adapter {
		return d.driver.Run(ctx, req, event)
	}
	return runWithActivity(ctx, req, event, runIdleTimeout, d.driver.Run)
}

func runWithActivity(parent context.Context, req domain.RunRequest, event func(domain.ProviderEvent) error, idle time.Duration, run driverRun) (domain.ExecutionReceipt, error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	start := time.Now()
	w := &runWatch{cancel: cancel, idle: idle, lastProgress: start, deadline: start.Add(idle), tools: make(map[string][sha256.Size]byte)}
	w.timer = time.AfterFunc(idle, w.expire)
	if req.OpenQuestion != nil {
		req.OpenQuestion = w.observeQuestions(ctx, req.OpenQuestion)
	}
	if event != nil {
		next := event
		event = func(e domain.ProviderEvent) error {
			w.observe(e)
			return next(e)
		}
	}
	out, err := run(ctx, req, event)
	w.mu.Lock()
	w.timer.Stop()
	w.deadline = time.Time{}
	expired := w.expired
	w.mu.Unlock()
	if out.Interruption.Message() == "" {
		out.Interruption = ""
	}
	if parent.Err() != nil || out.State != domain.RunUnknown && out.State != domain.RunNotStarted && out.State != "" {
		return out, err
	}
	if expired != "" {
		if out.State == "" {
			out.State = domain.RunUnknown
		}
		out.Interruption = expired
		out.Reason = expired.Message()
		return out, context.DeadlineExceeded
	}
	if (out.State == domain.RunUnknown || out.State == "") && (errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET)) {
		out.State = domain.RunUnknown
		out.Interruption = domain.RunDriverDisconnected
		out.Reason = out.Interruption.Message()
	}
	return out, err
}
