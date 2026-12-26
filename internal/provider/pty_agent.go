package provider

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"agentworkspace/internal/domain"
)

const ptyAgentProfile = "pty-agent-v1"
const ptyAgentVersion = nonInteractiveVersion

type ptyAgentInput struct {
	nonInteractiveInput
	RequestID string `json:"request_id"`
}

type ptyAgentFrame struct {
	Version               int
	Kind                  string
	RequestID             *string
	NativeSessionID       json.RawMessage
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

func (d *adapterDriver) runPTYAgent(ctx context.Context, req domain.RunRequest, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	receipt := domain.ExecutionReceipt{State: domain.RunNotStarted}
	if d.install() != domain.InstallPresent {
		return receipt, domain.Unavailable
	}
	requestID := rand.Text()
	var data []byte
	prepareInput := func(input domain.RunRequest) error {
		encoded, err := json.Marshal(ptyAgentInput{nonInteractiveInput: adapterInput(input), RequestID: requestID})
		if err != nil || len(encoded) >= maxWireFrame {
			return domain.Invalid
		}
		data = append(encoded, '\n')
		return nil
	}
	run := &adapterExecution{claim: sha256.Sum256([]byte(req.ClaimToken)), cancel: make(chan struct{})}
	selection := d.boundSelection()
	stream := ptyAgentStream{update: make(chan struct{}, 1)}
	marker := ""
	forget := func() {
		d.forget(receipt.Process)
		if marker != "" {
			_ = os.Remove(marker)
		}
	}
	launch := terminalLaunch{
		driver: d, request: req, size: domain.TerminalSize{Rows: 24, Cols: 80},
		TerminalCallbacks: domain.TerminalCallbacks{Output: stream.append, Disconnected: func() {}},
		prepareInput:      prepareInput,
	}
	launch.bindAgent = func(pid int, lease domain.TerminalLease) error {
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
		d.mu.Lock()
		if d.closed {
			d.mu.Unlock()
			forget()
			return domain.Unavailable
		}
		receipt.Process, d.active[process] = process, run
		d.mu.Unlock()
		if err := event(domain.ProviderEvent{Process: &process, Selection: selection}); err != nil {
			return err
		}
		if cancelRequested(run.cancel) {
			return errAdapterCancelRequested
		}
		return nil
	}
	process, err := launch.start(ctx)
	if err != nil {
		if receipt.Process.PID != 0 {
			reconcile, stop := context.WithTimeout(context.Background(), 2*time.Second)
			state, inspectErr := d.Inspect(reconcile, receipt.Process)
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
	caps := d.Spec().Capabilities
	if req.Boundary != nil {
		receipt.BoundaryEnforcement = domain.BoundaryEnforced
	}
	receipt, promptCacheKeyApplied, drained, err := runPTYProtocol(ctx, process, &stream, run.cancel, data, requestID, req, caps.Resume || caps.Compact, receipt, event)
	if drained {
		forget()
	}
	if err == nil && receipt.State == domain.RunSucceeded && selection.Bound() && d.install() == domain.InstallPresent {
		receipt.Provider = &domain.ProviderRunEvidence{
			Selection:             selection,
			Trust:                 d.runTrust(),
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

func runPTYProtocol(ctx context.Context, process domain.TerminalProcess, stream *ptyAgentStream, cancel <-chan struct{}, data []byte, requestID string, req domain.RunRequest, sessionAware bool,
	receipt domain.ExecutionReceipt, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, *bool, bool, error) {
	wait := make(chan domain.TerminalExit, 1)
	go func() { wait <- process.Wait() }()
	activity := activitySink{event: event, token: req.MCPToken}
	compact := req.Prompt == ""
	var sessionID string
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
				"native_session_id": &frame.NativeSessionID, "usage": &frame.Usage, "context_window": &frame.ContextWindow,
				"prompt_cache_key_applied": &frame.PromptCacheKeyApplied,
			}, false); err != nil || frame.Version != ptyAgentVersion {
				return protocolError
			}
			hasDoneFields := frame.NativeSessionID != nil || frame.Model != nil || frame.Usage != nil || frame.ContextWindow != nil || frame.PromptCacheKeyApplied != nil
			if stage == "ready" {
				if frame.Kind != "ready" || frame.Text != nil || frame.Status != nil || frame.RequestID != nil || hasDoneFields {
					return protocolError
				}
				for data := data; len(data) != 0; {
					if cancelRequested(cancel) {
						return errAdapterCancelRequested
					}
					if err := ctx.Err(); err != nil {
						return err
					}
					n := min(len(data), terminalBlockSize)
					if n == len(data) {
						stage = "sending"
					}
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
				if compact || frame.Text == nil || *frame.Text == "" || frame.Status != nil || hasDoneFields {
					return protocolError
				}
				if !sessionAware && receipt.AcceptedAt == nil {
					if err := acknowledge(&receipt, event); err != nil {
						return err
					}
				}
				text.WriteString(*frame.Text)
				if req.NativeSessionID != "" {
					continue
				}
				if err := activity.emit(domain.ProviderActivity{Text: *frame.Text, Phase: domain.LiveResponding}); err != nil {
					return err
				}
			case "done":
				if frame.Status == nil || frame.Text != nil {
					return protocolError
				}
				sessionID, err = adapterSessionID(frame.NativeSessionID, req)
				if err != nil {
					return err
				}
				switch {
				case compact && *frame.Status == "compacted", !compact && *frame.Status == "succeeded":
					result = domain.RunSucceeded
				case !compact && *frame.Status == "failed":
					result = domain.RunFailed
				default:
					return protocolError
				}
				var modelName string
				if frame.Model != nil && (req.MCPToken == "" || !strings.Contains(*frame.Model, req.MCPToken)) {
					modelName = *frame.Model
				}
				parsedUsage, parsedWindow, teleErr := decodeAdapterTelemetry(modelName, req.ClaimToken, req.ContextGeneration, frame.Usage, frame.ContextWindow)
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
			if compact && stage == "ready" {
				receipt.State, receipt.Reason = domain.RunNotStarted, "未能在原会话上发出压缩请求"
				if failure == nil {
					failure = protocolError
				}
				return receipt, nil, true, failure
			}
			if !compact && cancelled && exit.Cancelled && (failure == nil || errors.Is(failure, errAdapterCancelRequested)) {
				receipt.State, receipt.FinishedAt = domain.RunAborted, &now
				return receipt, nil, true, nil
			}
			if failure != nil {
				return unknownPTYReceipt(receipt), nil, true, failure
			}
			if result == "" {
				return unknownPTYReceipt(receipt), nil, true, io.ErrUnexpectedEOF
			}
			if !exit.OutputComplete || !stream.complete() || exit.Code == nil ||
				(result != domain.RunSucceeded || *exit.Code != 0) && (result != domain.RunFailed || *exit.Code != 1) {
				return unknownPTYReceipt(receipt), nil, true, protocolError
			}
			receipt.NativeSessionID = sessionID
			if !compact && receipt.AcceptedAt == nil {
				if err := acknowledge(&receipt, event); err != nil {
					return unknownPTYReceipt(receipt), nil, true, err
				}
			}
			if req.NativeSessionID != "" && text.Len() != 0 {
				if err := activity.emit(domain.ProviderActivity{Text: text.String(), Phase: domain.LiveResponding}); err != nil {
					return unknownPTYReceipt(receipt), nil, true, err
				}
			}
			receipt.State, receipt.Text, receipt.FinishedAt = result, redactDriverText(text.String(), req.MCPToken), &now
			receipt.Usage = usage
			if result == domain.RunSucceeded && contextWindow != nil {
				contextWindow.NativeSessionID = sessionID
				receipt.ContextWindow = contextWindow
			}
			if result == domain.RunFailed {
				receipt.Reason = "终端适配器报告执行失败"
			}
			return receipt, promptCacheKeyApplied, true, nil
		}
	}
}
