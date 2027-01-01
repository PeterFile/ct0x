package provider

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"syscall"
	"time"

	"agentworkspace/internal/domain"
)

const nonInteractiveVersion = 1

type adapterMCP struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

type nonInteractiveInput struct {
	Version         int         `json:"version"`
	Prompt          string      `json:"prompt"`
	SystemPrompt    string      `json:"system_prompt,omitempty"`
	Model           string      `json:"model,omitempty"`
	ThinkingLevel   string      `json:"thinking_level,omitempty"`
	PromptCacheKey  string      `json:"prompt_cache_key,omitempty"`
	NativeSessionID string      `json:"native_session_id,omitempty"`
	Operation       string      `json:"operation,omitempty"`
	MCP             *adapterMCP `json:"mcp,omitempty"`
}

func adapterInput(req domain.RunRequest) nonInteractiveInput {
	input := nonInteractiveInput{
		Version:         nonInteractiveVersion,
		Prompt:          req.Prompt,
		SystemPrompt:    req.SystemPrompt,
		Model:           req.Model,
		ThinkingLevel:   req.ThinkingLevel,
		PromptCacheKey:  req.PromptCacheKey,
		NativeSessionID: req.NativeSessionID,
	}
	if req.Prompt == "" && req.NativeSessionID != "" {
		input.Operation = "compact"
	}
	if req.MCPURL != "" && req.MCPToken != "" {
		input.MCP = &adapterMCP{URL: req.MCPURL, Token: req.MCPToken}
	}
	return input
}

func adapterSessionID(raw json.RawMessage, req domain.RunRequest) (string, error) {
	if raw == nil && req.NativeSessionID == "" {
		return "", nil
	}
	var id string
	if json.Unmarshal(raw, &id) != nil || !nativeID.MatchString(id) ||
		req.NativeSessionID != "" && id != req.NativeSessionID ||
		req.ClaimToken != "" && strings.Contains(id, req.ClaimToken) ||
		req.MCPToken != "" && strings.Contains(id, req.MCPToken) {
		return "", protocolError
	}
	return id, nil
}

type nonInteractiveReceipt struct {
	Version               int
	Status                string
	Text                  string
	NativeSessionID       json.RawMessage
	Model                 *string
	Usage                 json.RawMessage
	ContextWindow         json.RawMessage
	PromptCacheKeyApplied *bool
}

func decodeAdapterTelemetry(model, claimToken, generation string, rawUsage, rawWindow json.RawMessage) (*domain.Usage, *domain.ContextWindowObservation, error) {
	var usage *domain.Usage
	if len(rawUsage) > 0 && string(rawUsage) != "null" {
		var inTok, cacheTok, outTok *int64
		if decodeExactJSONObject(rawUsage, map[string]any{
			"input_tokens":      &inTok,
			"cache_read_tokens": &cacheTok,
			"output_tokens":     &outTok,
		}, false) != nil {
			return nil, nil, protocolError
		}
		if (inTok == nil && cacheTok == nil && outTok == nil) ||
			(inTok != nil && *inTok < 0) ||
			(cacheTok != nil && *cacheTok < 0) ||
			(outTok != nil && *outTok < 0) {
			return nil, nil, protocolError
		}
		usage = &domain.Usage{}
		if inTok != nil {
			usage.InputTokens = *inTok
		}
		if cacheTok != nil {
			usage.CacheReadTokens = *cacheTok
		}
		if outTok != nil {
			usage.OutputTokens = *outTok
		}
	}
	var window *domain.ContextWindowObservation
	if len(rawWindow) > 0 && string(rawWindow) != "null" {
		var winTok *int64
		var latestTok *int64
		var basisStr string
		if decodeExactJSONObject(rawWindow, map[string]any{
			"window_tokens": &winTok,
			"latest_tokens": &latestTok,
			"basis":         &basisStr,
		}, false) != nil || winTok == nil || *winTok <= 0 || (latestTok != nil && *latestTok < 0) {
			return nil, nil, protocolError
		}
		basis := domain.ContextWindowSampled
		switch basisStr {
		case "":
		case string(domain.ContextWindowSampled):
			basis = domain.ContextWindowSampled
		case string(domain.ContextWindowEstimated):
			basis = domain.ContextWindowEstimated
		default:
			return nil, nil, protocolError
		}
		if generation != "" && model != "" && strings.TrimSpace(model) == model && (claimToken == "" || !strings.Contains(model, claimToken)) {
			window = &domain.ContextWindowObservation{
				Generation:   generation,
				Model:        model,
				Basis:        basis,
				WindowTokens: *winTok,
				LatestTokens: latestTok,
				ObservedAt:   time.Now().UTC(),
			}
		}
	}
	return usage, window, nil
}

func decodeNonInteractiveReceipt(raw json.RawMessage) (nonInteractiveReceipt, error) {
	var receipt nonInteractiveReceipt
	fields := map[string]any{
		"version":                  &receipt.Version,
		"status":                   &receipt.Status,
		"text":                     &receipt.Text,
		"native_session_id":        &receipt.NativeSessionID,
		"model":                    &receipt.Model,
		"usage":                    &receipt.Usage,
		"context_window":           &receipt.ContextWindow,
		"prompt_cache_key_applied": &receipt.PromptCacheKeyApplied,
	}
	if decodeExactJSONObject(raw, fields, false) != nil || receipt.Version != nonInteractiveVersion {
		return nonInteractiveReceipt{}, protocolError
	}
	return receipt, nil
}

func runNonInteractive(w *wire, req domain.RunRequest, cancel <-chan struct{}, activity *activitySink) (adapterResult, error) {
	input := adapterInput(req)
	compact := input.Operation == "compact"
	inputSent := false
	if !cancelRequested(cancel) {
		if err := w.send(input); err != nil {
			if compact {
				return adapterResult{state: domain.RunNotStarted}, err
			}
			return adapterResult{}, err
		}
		inputSent = true
	} else if compact {
		return adapterResult{state: domain.RunNotStarted}, errAdapterCancelRequested
	}
	_ = w.input.Close()
	if inputSent && !compact {
		if err := activity.emit(domain.ProviderActivity{Phase: domain.LiveAwaitingReceipt}); err != nil {
			return adapterResult{}, err
		}
	}
	signalled := false
	read := func() (json.RawMessage, error) {
		raw, err := w.next(cancel)
		if !errors.Is(err, errAdapterCancelRequested) {
			return raw, err
		}
		cancel = nil
		err = signalIdentity(w.identity)
		if err != nil && !errors.Is(err, syscall.ESRCH) && !errors.Is(err, os.ErrNotExist) {
			return nil, protocolError
		}
		signalled = err == nil
		return w.next(nil)
	}
	raw, err := read()
	if err != nil {
		return adapterResult{}, err
	}
	signalledBeforeReceipt := signalled
	receipt, err := decodeNonInteractiveReceipt(raw)
	if err != nil {
		return adapterResult{}, err
	}
	if req.Boundary != nil && req.Boundary.Relay != nil && receipt.NativeSessionID != nil {
		return adapterResult{}, protocolError
	}
	var sessionID string
	if inputSent {
		sessionID, err = adapterSessionID(receipt.NativeSessionID, req)
		if err != nil {
			return adapterResult{}, err
		}
	} else if receipt.NativeSessionID != nil {
		return adapterResult{}, protocolError
	}
	var modelName string
	if receipt.Model != nil {
		modelName = *receipt.Model
	}
	usage, contextWindow, err := decodeAdapterTelemetry(modelName, req.ClaimToken, req.ContextGeneration, receipt.Usage, receipt.ContextWindow)
	if err != nil {
		return adapterResult{}, err
	}
	if inputSent && !compact {
		if err := activity.emit(domain.ProviderActivity{Phase: domain.LiveCheckingReceipt}); err != nil {
			return adapterResult{}, err
		}
	}
	if _, err := read(); !errors.Is(err, io.EOF) {
		return adapterResult{}, protocolError
	}
	if compact {
		if receipt.Status != "compacted" {
			return adapterResult{}, protocolError
		}
		return adapterResult{state: domain.RunSucceeded, nativeSessionID: sessionID}, nil
	}
	out := adapterResult{
		accepted:              inputSent,
		nativeSessionID:       sessionID,
		text:                  redactDriverText(receipt.Text, req.MCPToken),
		usage:                 usage,
		promptCacheKeyApplied: receipt.PromptCacheKeyApplied,
	}
	switch receipt.Status {
	case "succeeded":
		if !inputSent {
			return adapterResult{}, protocolError
		}
		out.state, out.exitCode = domain.RunSucceeded, 0
		if contextWindow != nil {
			contextWindow.NativeSessionID = sessionID
		}
		out.contextWindow = contextWindow
	case "failed":
		out.state, out.exitCode, out.reason = domain.RunFailed, 1, "提供方报告执行失败"
	case "cancelled":
		if !signalledBeforeReceipt {
			return adapterResult{}, protocolError
		}
		out.state, out.exitCode = domain.RunAborted, 2
	default:
		return adapterResult{}, protocolError
	}
	return out, nil
}
