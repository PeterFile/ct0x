package provider

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"syscall"

	"agentworkspace/internal/domain"
)

const nonInteractiveVersion = 1

type nonInteractiveInput struct {
	Version       int    `json:"version"`
	Prompt        string `json:"prompt"`
	SystemPrompt  string `json:"system_prompt,omitempty"`
	Model         string `json:"model,omitempty"`
	ThinkingLevel string `json:"thinking_level,omitempty"`
}

type nonInteractiveReceipt struct {
	Version int
	Status  string
	Text    string
}

func decodeNonInteractiveReceipt(raw json.RawMessage) (nonInteractiveReceipt, error) {
	var receipt nonInteractiveReceipt
	fields := map[string]any{
		"version": &receipt.Version,
		"status":  &receipt.Status,
		"text":    &receipt.Text,
	}
	if decodeExactJSONObject(raw, fields, false) != nil || receipt.Version != nonInteractiveVersion {
		return nonInteractiveReceipt{}, protocolError
	}
	return receipt, nil
}

func runNonInteractive(w *wire, req domain.RunRequest, cancel <-chan struct{}, activity *activitySink) (adapterResult, error) {
	inputSent := false
	if !cancelRequested(cancel) {
		input := nonInteractiveInput{Version: nonInteractiveVersion, Prompt: req.Prompt, SystemPrompt: req.SystemPrompt,
			Model: req.Model, ThinkingLevel: req.ThinkingLevel}
		if err := w.send(input); err != nil {
			return adapterResult{}, err
		}
		inputSent = true
	}
	_ = w.input.Close()
	if inputSent {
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
	if inputSent {
		if err := activity.emit(domain.ProviderActivity{Phase: domain.LiveCheckingReceipt}); err != nil {
			return adapterResult{}, err
		}
	}
	if _, err := read(); !errors.Is(err, io.EOF) {
		return adapterResult{}, protocolError
	}
	out := adapterResult{accepted: inputSent, text: receipt.Text}
	switch receipt.Status {
	case "succeeded":
		if !inputSent {
			return adapterResult{}, protocolError
		}
		out.state, out.exitCode = domain.RunSucceeded, 0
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
