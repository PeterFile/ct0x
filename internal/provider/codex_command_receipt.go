package provider

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strconv"

	"agentworkspace/internal/domain"
)

var codexCommandFailure = regexp.MustCompile(`^Chunk ID: [0-9a-f]{6}\nWall time: [0-9]{1,9}\.[0-9]{4} seconds\nProcess exited with code ([1-9][0-9]{0,2})\nOriginal token count: [0-9]{1,12}\nOutput:\n`)

type codexCommandReceipts struct {
	byCall  map[string]*codexCommandReceipt
	ordered []*codexCommandReceipt
}

type codexCommandReceipt struct {
	id                                 string
	requested, answered, started, skip bool
	exitCode                           int
}

func (r *codexCommandReceipts) entry(id string) *codexCommandReceipt {
	if found := r.byCall[id]; found != nil {
		return found
	}
	if len(r.byCall) >= 256 || !nativeID.MatchString(id) {
		return nil
	}
	if r.byCall == nil {
		r.byCall = make(map[string]*codexCommandReceipt)
	}
	entry := &codexCommandReceipt{id: id}
	r.byCall[id] = entry
	return entry
}

func (r *codexCommandReceipts) structured(item codexItem) {
	if item.Type != "commandExecution" {
		return
	}
	if entry := r.entry(item.ID); entry != nil {
		entry.started = true
		entry.skip = entry.skip || codexCompletedToolState(item) != ""
	}
}

func isCodexRawFunction(frame codexFrame) bool {
	return frame.Method == "rawResponseItem/completed" && len(frame.Params) <= 64<<10 &&
		bytes.Contains(frame.Params, []byte(`"function_call`))
}

func (t *codexTurnEvents) observeRawCommand(params json.RawMessage) error {
	if t.terminal != nil || t.activity.event == nil || t.thread == "" || t.turn == "" {
		return nil
	}
	var thread, turn string
	var item json.RawMessage
	if decodeExactJSONObject(params, map[string]any{"threadId": &thread, "turnId": &turn, "item": &item}, true) != nil || thread != t.thread || turn != t.turn {
		return nil
	}
	var kind, id, name, output string
	if decodeExactJSONObject(item, map[string]any{"type": &kind, "call_id": &id, "name": &name, "output": &output}, true) != nil || (kind != "function_call" && kind != "function_call_output") {
		return nil
	}
	entry := t.commandReceipts.entry(id)
	if entry == nil || entry.skip {
		return nil
	}
	if kind == "function_call" {
		if name != "exec_command" {
			entry.skip = true
			return nil
		}
		if !entry.requested {
			entry.requested = true
			t.commandReceipts.ordered = append(t.commandReceipts.ordered, entry)
			if !entry.started {
				return t.publishCommandReceipt(entry, domain.LiveToolPending)
			}
		}
		return nil
	}
	code := 0
	if match := codexCommandFailure.FindStringSubmatch(output); match != nil {
		code, _ = strconv.Atoi(match[1])
	}
	if code > 255 || entry.answered && entry.exitCode != code {
		code = 0
	}
	entry.answered, entry.exitCode = true, code
	return nil
}

func (t *codexTurnEvents) publishCommandReceipt(entry *codexCommandReceipt, state domain.LiveToolState) error {
	tool := domain.ProviderToolActivity{Key: entry.id, Kind: domain.LiveCommand, State: state}
	tool.Name = "commandExecution"
	if state == domain.LiveToolFailed {
		tool.Error = traceErrorText(nil, &entry.exitCode)
	}
	return t.activity.emit(domain.ProviderActivity{Tool: &tool})
}

func (t *codexTurnEvents) publishMissingCommands() error {
	for _, entry := range t.commandReceipts.ordered {
		if entry.skip || entry.exitCode == 0 {
			continue
		}
		if err := t.publishCommandReceipt(entry, domain.LiveToolFailed); err != nil {
			return err
		}
	}
	return nil
}
