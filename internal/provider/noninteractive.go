package provider

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"syscall"
	"unicode/utf8"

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
	Version uniqueJSONField[int]
	Status  uniqueJSONField[string]
	Text    uniqueJSONField[string]
}

type uniqueJSONField[T any] struct {
	value T
	seen  bool
}

func (f *uniqueJSONField[T]) UnmarshalJSON(raw []byte) error {
	if f.seen {
		return protocolError
	}
	f.seen = true
	return json.Unmarshal(raw, &f.value)
}

func decodeNonInteractiveReceipt(raw json.RawMessage) (nonInteractiveReceipt, error) {
	if !utf8.Valid(raw) {
		return nonInteractiveReceipt{}, protocolError
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if start, err := dec.Token(); err != nil || start != json.Delim('{') {
		return nonInteractiveReceipt{}, protocolError
	}
	var receipt nonInteractiveReceipt
	fields := map[string]json.Unmarshaler{
		"version": &receipt.Version,
		"status":  &receipt.Status,
		"text":    &receipt.Text,
	}
	for dec.More() {
		token, err := dec.Token()
		name, _ := token.(string)
		field := fields[name]
		if err != nil || field == nil || dec.Decode(field) != nil {
			return nonInteractiveReceipt{}, protocolError
		}
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') {
		return nonInteractiveReceipt{}, protocolError
	}
	if _, err := dec.Token(); err != io.EOF || receipt.Version.value != nonInteractiveVersion {
		return nonInteractiveReceipt{}, protocolError
	}
	return receipt, nil
}

func runNonInteractive(w *wire, req domain.RunRequest, cancel <-chan struct{}) (adapterResult, error) {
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
	if _, err := read(); !errors.Is(err, io.EOF) {
		return adapterResult{}, protocolError
	}
	out := adapterResult{accepted: inputSent, text: receipt.Text.value}
	switch receipt.Status.value {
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
