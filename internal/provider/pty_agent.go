package provider

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"agentworkspace/internal/domain"
)

const ptyAgentProfile = "pty-agent-v1"
const ptyAgentVersion = 1

type ptyAgentInput struct {
	nonInteractiveInput
	RequestID string `json:"request_id"`
}

type ptyAgentFrame struct {
	Version               int
	Kind                  string
	RequestID             *string
	Text                  *string
	Status                *string
	Model                 *string
	Usage                 json.RawMessage
	ContextWindow         json.RawMessage
	PromptCacheKeyApplied *bool
}

type ptyAgentStream struct {
	mu     sync.Mutex
	buffer []byte
	total  int
	full   bool
	update chan struct{}
}

func (s *ptyAgentStream) append(data []byte) {
	s.mu.Lock()
	if s.total+len(data) > maxWireFrame {
		s.full = true
	} else if !s.full {
		s.buffer = append(s.buffer, data...)
		s.total += len(data)
	}
	s.mu.Unlock()
	select {
	case s.update <- struct{}{}:
	default:
	}
}

func (s *ptyAgentStream) take() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.full {
		return nil, protocolError
	}
	index := bytes.LastIndexByte(s.buffer, '\n')
	if index < 0 {
		return nil, nil
	}
	lines := s.buffer[:index+1]
	s.buffer = s.buffer[index+1:]
	return lines, nil
}

func (s *ptyAgentStream) complete() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.full && len(s.buffer) == 0
}

func (r *Registry) runPTYAgent(ctx context.Context, d registeredAdapter, req domain.RunRequest, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	ctx, stop := context.WithTimeout(ctx, d.Timeout)
	defer stop()
	receipt := domain.ExecutionReceipt{State: domain.RunNotStarted}
	if d.install() != domain.InstallPresent {
		return receipt, domain.Unavailable
	}
	input := ptyAgentInput{
		nonInteractiveInput: nonInteractiveInput{
			Version: ptyAgentVersion, Prompt: req.Prompt, SystemPrompt: req.SystemPrompt,
			Model: req.Model, ThinkingLevel: req.ThinkingLevel, PromptCacheKey: req.PromptCacheKey,
		},
		RequestID: rand.Text(),
	}
	data, err := json.Marshal(input)
	if err != nil || len(data) >= maxWireFrame {
		return receipt, domain.Invalid
	}
	data = append(data, '\n')
	capsule, err := d.stage(ctx)
	if err != nil {
		return receipt, err
	}
	run := &adapterExecution{claim: sha256.Sum256([]byte(req.ClaimToken)), cancel: make(chan struct{})}
	selection := d.selection()
	stream := ptyAgentStream{update: make(chan struct{}, 1)}
	marker := ""
	forget := func() {
		r.forget(receipt.Process)
		if marker != "" {
			_ = os.Remove(marker)
		}
	}
	callbacks := terminalLaunchCallbacks{TerminalCallbacks: domain.TerminalCallbacks{
		Output: stream.append, Disconnected: func() {},
	}, bindAgent: func(pid int, lease domain.TerminalLease) error {
		process := lease.Process
		if lease.Worker.PID > 1 {
			var err error
			process, err = identify(pid)
			if err != nil || process.BootID != lease.Worker.BootID {
				return domain.Unavailable
			}
		}
		if process.PID != pid || process.PGID != pid || process.StartedAt == "" || process.BootID == "" {
			return domain.Unavailable
		}
		if lease.Worker.PID > 1 {
			if err := syncOpenCodeDirectory(filepath.Dir(filepath.Dir(d.production.root))); err != nil {
				return err
			}
			if err := syncOpenCodeDirectory(filepath.Dir(d.production.root)); err != nil {
				return err
			}
			if err := writeSandboxProcessMarker(d.production.root, "pty", sandboxProcessRecord{Process: process, Worker: &lease.Worker}); err != nil {
				return err
			}
			marker = sandboxProcessMarker(d.production.root, "pty", process)
		}
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			forget()
			return domain.Unavailable
		}
		receipt.Process, r.active[process] = process, run
		r.mu.Unlock()
		if err := event(domain.ProviderEvent{Process: &process, Selection: selection}); err != nil {
			return err
		}
		if cancelRequested(run.cancel) {
			return errAdapterCancelRequested
		}
		if d.install() != domain.InstallPresent {
			return domain.Unavailable
		}
		return nil
	}}
	process, err := launchTerminal(ctx, capsule, domain.TerminalSize{Rows: 24, Cols: 80}, callbacks)
	if err != nil {
		if receipt.Process.PID != 0 {
			reconcile, stop := context.WithTimeout(context.Background(), 2*time.Second)
			state, inspectErr := r.Inspect(reconcile, receipt.Process)
			stop()
			if inspectErr != nil || state != domain.ProcessAbsent {
				return unknownPTYReceipt(receipt), err
			}
			forget()
		}
		if errors.Is(err, errAdapterCancelRequested) {
			now := time.Now().UTC()
			receipt.State, receipt.FinishedAt = domain.RunAborted, &now
			return receipt, nil
		}
		return receipt, err
	}
	receipt, promptCacheKeyApplied, drained, err := runPTYProtocol(ctx, process, &stream, run.cancel, data, input.RequestID, req.ClaimToken, req.ContextGeneration, req.MCPToken, receipt, event)
	if drained {
		forget()
	}
	if err == nil && receipt.State == domain.RunSucceeded && selection.Bound() && d.install() == domain.InstallPresent {
		receipt.Provider = &domain.ProviderRunEvidence{
			Selection:             selection,
			Trust:                 domain.ProviderSandbox,
			ObservedAt:            *receipt.FinishedAt,
			PromptCacheKeyApplied: promptCacheKeyApplied,
		}
		if strings.TrimSpace(receipt.Text) != "" {
			receipt.Provider.Outcome = domain.ModelResponse
		}
	}
	return receipt, err
}

func unknownPTYReceipt(receipt domain.ExecutionReceipt) domain.ExecutionReceipt {
	receipt.State, receipt.Reason = domain.RunUnknown, "终端适配器未返回可核验的终态，需对账"
	return receipt
}

func runPTYProtocol(ctx context.Context, process domain.TerminalProcess, stream *ptyAgentStream, cancel <-chan struct{}, data []byte, requestID, claimToken, generation, token string,
	receipt domain.ExecutionReceipt, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, *bool, bool, error) {
	wait := make(chan domain.TerminalExit, 1)
	go func() { wait <- process.Wait() }()
	activity := activitySink{event: event, token: token}
	stage := "ready"
	var result domain.RunState
	var text strings.Builder
	var failure error
	var usage *domain.Usage
	var contextWindow *domain.ContextWindowObservation
	var promptCacheKeyApplied *bool
	stopping := false
	cancelled := false
	consume := func() error {
		lines, err := stream.take()
		if err != nil {
			return err
		}
		for len(lines) > 0 {
			var line []byte
			line, lines, _ = bytes.Cut(lines, []byte{'\n'})
			var frame ptyAgentFrame
			if err := decodeExactJSONObject(line, map[string]any{
				"version": &frame.Version, "type": &frame.Kind, "request_id": &frame.RequestID,
				"text": &frame.Text, "status": &frame.Status, "model": &frame.Model,
				"usage": &frame.Usage, "context_window": &frame.ContextWindow,
				"prompt_cache_key_applied": &frame.PromptCacheKeyApplied,
			}, false); err != nil || frame.Version != ptyAgentVersion {
				return protocolError
			}
			hasDoneTelemetry := frame.Model != nil || frame.Usage != nil || frame.ContextWindow != nil || frame.PromptCacheKeyApplied != nil
			if stage == "ready" {
				if frame.Kind != "ready" || frame.Text != nil || frame.Status != nil || frame.RequestID != nil || hasDoneTelemetry {
					return protocolError
				}
				for data := data; len(data) != 0; {
					if cancelRequested(cancel) {
						return errAdapterCancelRequested
					}
					n := min(len(data), 4096)
					if err := process.Input(ctx, data[:n]); err != nil {
						return err
					}
					data = data[n:]
				}
				stage = "running"
				continue
			}
			if stage != "running" || frame.RequestID == nil || *frame.RequestID != requestID {
				return protocolError
			}
			switch frame.Kind {
			case "delta":
				if frame.Text == nil || *frame.Text == "" || frame.Status != nil || hasDoneTelemetry {
					return protocolError
				}
				if receipt.AcceptedAt == nil {
					if err := acknowledge(&receipt, event); err != nil {
						return err
					}
				}
				text.WriteString(*frame.Text)
				if err := activity.emit(domain.ProviderActivity{Text: *frame.Text, Phase: domain.LiveResponding}); err != nil {
					return err
				}
			case "done":
				if frame.Status == nil || frame.Text != nil {
					return protocolError
				}
				switch *frame.Status {
				case "succeeded":
					result = domain.RunSucceeded
				case "failed":
					result = domain.RunFailed
				default:
					return protocolError
				}
				var modelName string
				if frame.Model != nil {
					modelName = *frame.Model
				}
				parsedUsage, parsedWindow, teleErr := decodeAdapterTelemetry(modelName, claimToken, generation, frame.Usage, frame.ContextWindow)
				if teleErr != nil {
					return teleErr
				}
				usage = parsedUsage
				contextWindow = parsedWindow
				promptCacheKeyApplied = frame.PromptCacheKeyApplied
				stage = "done"
			default:
				return protocolError
			}
		}
		return nil
	}
	stop := func() {
		if !stopping {
			stopping = true
			_ = process.Cancel(context.Background())
		}
	}
	for {
		select {
		case <-ctx.Done():
			if failure == nil {
				failure = ctx.Err()
			}
			ctx = context.WithoutCancel(ctx)
			stop()
		case <-cancel:
			cancel = nil
			cancelled = true
			stop()
		case <-stream.update:
			if !stopping && failure == nil {
				if failure = consume(); failure != nil {
					cancelled = errors.Is(failure, errAdapterCancelRequested)
					stop()
				}
			}
		case exit := <-wait:
			if failure == nil && !stopping {
				failure = consume()
			}
			if !exit.Drained {
				return unknownPTYReceipt(receipt), nil, false, protocolError
			}
			now := time.Now().UTC()
			if cancelled && exit.Cancelled && (failure == nil || errors.Is(failure, errAdapterCancelRequested)) {
				receipt.State, receipt.FinishedAt = domain.RunAborted, &now
				return receipt, nil, true, nil
			}
			if failure != nil {
				return unknownPTYReceipt(receipt), nil, true, failure
			}
			if !exit.OutputComplete || !stream.complete() || exit.Code == nil ||
				(result != domain.RunSucceeded || *exit.Code != 0) && (result != domain.RunFailed || *exit.Code != 1) {
				return unknownPTYReceipt(receipt), nil, true, protocolError
			}
			if receipt.AcceptedAt == nil {
				if err := acknowledge(&receipt, event); err != nil {
					return unknownPTYReceipt(receipt), nil, true, err
				}
			}
			receipt.State, receipt.Text, receipt.FinishedAt = result, text.String(), &now
			receipt.Usage = usage
			if result == domain.RunSucceeded {
				receipt.ContextWindow = contextWindow
			}
			if token != "" {
				receipt.Text = strings.ReplaceAll(receipt.Text, token, "[已脱敏]")
			}
			if result == domain.RunFailed {
				receipt.Reason = "终端适配器报告执行失败"
			}
			return receipt, promptCacheKeyApplied, true, nil
		}
	}
}
