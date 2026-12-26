package provider

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

type codexQuestion struct {
	id                 json.RawMessage
	prompt             domain.NativePrompt
	request            codexInput
	resolved, received bool
	operation          commandOperation
	permission         *codexTurnEvents
	reject, decision   string
	autoDeclined       bool
}

type codexInput struct {
	ThreadID, TurnID, ItemID string
	AutoResolutionMs         *uint64
	IsBlocking               bool
	Questions                []struct {
		ID, Header, Question string
		IsOther, IsSecret    bool
		Options              []struct{ Label, Description string }
	}
}

func (c *codexProtocol) rejectRequest(id json.RawMessage) error {
	return c.w.send(map[string]any{"id": id, "error": map[string]any{"code": -32601, "message": "提供方客户端请求未获授权"}})
}

func (in codexInput) question(t *codexTurnEvents) (domain.NativeQuestion, bool) {
	var out domain.NativeQuestion
	if in.ThreadID != t.thread || in.TurnID != t.turn || t.terminal != nil || in.ItemID == "" || len(in.Questions) == 0 || len(in.Questions) > 12 {
		return out, false
	}
	out.Key = "codex:" + in.TurnID + ":" + in.ItemID
	out.NativeSessionID = t.thread
	if ms := in.AutoResolutionMs; ms != nil {
		if *ms == 0 || *ms > math.MaxInt64/uint64(time.Millisecond) {
			return out, false
		}
		at := time.Now().UTC().Add(time.Duration(*ms) * time.Millisecond)
		out.ExpiresAt = &at
	}
	out.Text = "请确认以下问题"
	seen := make(map[string]bool)
	for i, item := range in.Questions {
		if item.IsSecret || strings.TrimSpace(item.ID) == "" || seen[item.ID] || strings.TrimSpace(item.Question) == "" {
			return out, false
		}
		seen[item.ID] = true
		if len(in.Questions) == 1 {
			out.Text = item.Question
			if len(item.Options) == 0 {
				return out, true
			}
		}
		if len(item.Options) < 2 || len(item.Options) > 20 {
			return out, false
		}
		q := domain.QuestionItem{ID: domain.ID(fmt.Sprintf("q%d", i+1)), Text: item.Question, Kind: domain.QuestionSingle}
		for j, option := range item.Options {
			q.Options = append(q.Options, domain.QuestionOption{ID: domain.ID(fmt.Sprintf("o%d", j+1)), Label: option.Label, Impact: option.Description})
		}
		out.Items = append(out.Items, q)
	}
	return out, true
}

func (q *codexQuestion) requestFrame(c *codexProtocol, t *codexTurnEvents, frame codexFrame, open domain.OpenQuestion) error {
	var text string
	var number int64
	if len(frame.ID) == 0 || len(frame.ID) > 1024 || string(frame.ID) == "null" ||
		(json.Unmarshal(frame.ID, &number) != nil && (json.Unmarshal(frame.ID, &text) != nil || text == "")) {
		return protocolError
	}
	if cancelRequested(c.interrupt) {
		return c.rejectRequest(frame.ID)
	}
	if digest, exists := t.approvalIDs[rpcRequestID(frame.ID)]; exists {
		if frame.Method != "item/commandExecution/requestApproval" || sha256.Sum256(frame.Params) != digest {
			return protocolError
		}
		return nil
	}
	switch frame.Method {
	case "item/commandExecution/requestApproval":
		if q.resolved {
			if err := q.resumed(c); err != nil {
				return err
			}
		}
		err := q.openPermission(c, t, frame, open)
		if err == nil {
			return nil
		}
		t.blockApproval(err)
		if cancelRequested(c.interrupt) {
			return nil
		}
	case "item/fileChange/requestApproval", "item/permissions/requestApproval", "execCommandApproval", "applyPatchApproval":
		t.permissionFailure = approvalBlocked
	case "mcpServer/elicitation/request":
		var thread, turn, kind string
		var meta json.RawMessage
		fields := map[string]any{"threadId": &thread, "turnId": &turn, "_meta": &meta}
		if t.terminal == nil && decodeExactJSONObject(frame.Params, fields, true) == nil && thread == t.thread && turn == t.turn &&
			decodeExactJSONObject(meta, map[string]any{"codex_approval_kind": &kind}, true) == nil && kind == "mcp_tool_call" {
			t.permissionFailure = "Codex 请求确认 MCP 工具调用。平台无法核对具体调用，请在 Codex 中确认后继续。"
		}
	}
	if open == nil || frame.Method != "item/tool/requestUserInput" {
		return c.rejectRequest(frame.ID)
	}
	var input codexInput
	if json.Unmarshal(frame.Params, &input) != nil {
		return c.rejectRequest(frame.ID)
	}
	question, ok := input.question(t)
	if !ok {
		return c.rejectRequest(frame.ID)
	}
	if q.id != nil {
		if string(frame.ID) == string(q.id) {
			return nil
		}
		if !q.resolved || q.request.ItemID == input.ItemID {
			return c.rejectRequest(frame.ID)
		}
		if err := q.resumed(c); err != nil {
			return err
		}
	}
	prompt, err := open(c.w.ctx, question)
	if err != nil {
		return c.rejectRequest(frame.ID)
	}
	*q = codexQuestion{id: frame.ID, prompt: prompt, request: input}
	return nil
}

func (t *codexTurnEvents) blockApproval(err error) {
	if errors.Is(err, domain.PreconditionFailed) {
		t.staleApproval = true
	} else {
		t.permissionFailure = approvalBlocked
	}
}

func (q *codexQuestion) openPermission(c *codexProtocol, t *codexTurnEvents, frame codexFrame, open domain.OpenQuestion) error {
	var kind, environment, thread, turn, item string
	var ignore json.RawMessage
	var options []json.RawMessage
	var op commandOperation
	key := rpcRequestID(frame.ID)
	if key == "" || q.id != nil || t.terminal != nil || len(t.approvalIDs) >= 256 || decodeExactJSONObject(frame.Params, map[string]any{
		"threadId": &thread, "turnId": &turn, "itemId": &item, "kind": &kind, "environmentId": &environment, "command": &op.command, "cwd": &op.cwd, "availableDecisions": &options,
		"startedAtMs": &ignore, "reason": &ignore, "commandActions": &ignore, "proposedExecpolicyAmendment": &ignore,
	}, false) != nil || thread != t.thread || turn != t.turn || kind != "command" || environment != "local" || op.command == "" || t.commands[item] != op {
		return domain.Forbidden
	}
	allow, deny := false, ""
	for _, option := range options {
		switch string(option) {
		case `"accept"`:
			allow = true
		case `"decline"`:
			deny = "decline"
		case `"cancel"`:
			if deny == "" {
				deny = "cancel"
			}
		}
	}
	if !allow || deny == "" {
		return domain.Forbidden
	}
	prompt, err := op.prompt(c.w.ctx, open, thread, "codex-permission:"+turn+":"+item, "Codex", t.activity.token)
	if err != nil {
		return err
	}
	if t.approvalIDs == nil {
		t.approvalIDs = make(map[string][sha256.Size]byte)
	}
	t.approvalIDs[key] = sha256.Sum256(frame.Params)
	t.commands[item] = commandOperation{}
	*q = codexQuestion{id: frame.ID, request: codexInput{ItemID: item}, prompt: prompt, permission: t, operation: op, reject: deny}
	return nil
}

func (q *codexQuestion) reply(c *codexProtocol) error {
	if t := q.permission; t != nil {
		if q.decision == "" {
			answer, err := q.prompt.Claim(c.w.ctx)
			q.decision = q.reject
			if err == nil && allowOnce(answer) {
				q.decision = "accept"
			} else if err != nil || answer.Permission != domain.DenyOnce {
				q.autoDeclined = true
				t.blockApproval(err)
			}
		}
		if err := c.w.ctx.Err(); err != nil {
			return err
		}
		if cancelRequested(c.interrupt) || len(c.w.incoming) != 0 {
			return nil
		}
		q.prompt.Ready = nil
		return c.w.send(map[string]any{"id": q.id, "result": map[string]string{"decision": q.decision}})
	}
	answer, err := q.prompt.Claim(c.w.ctx)
	if cancelRequested(c.interrupt) {
		return nil
	}
	if err != nil {
		id := q.id
		q.close()
		return c.rejectRequest(id)
	}
	if len(answer.Answers) == 0 && strings.TrimSpace(answer.Text) == "" || len(answer.Answers) != 0 && len(answer.Answers) != len(q.request.Questions) {
		return protocolError
	}
	answers := make(map[string]map[string][]string)
	for i, item := range q.request.Questions {
		parts := []string{}
		if len(answer.Answers) == 0 {
			if i == 0 {
				parts = append(parts, answer.Text)
			}
		} else {
			selected := answer.Answers[i]
			if selected.QuestionID != domain.ID(fmt.Sprintf("q%d", i+1)) {
				return protocolError
			}
			for j, option := range item.Options {
				if len(selected.OptionIDs) == 1 && selected.OptionIDs[0] == domain.ID(fmt.Sprintf("o%d", j+1)) {
					parts = append(parts, option.Label)
				}
			}
			if len(selected.OptionIDs) != len(parts) || (len(parts) == 0 && strings.TrimSpace(selected.Text) == "") {
				return protocolError
			}
			if selected.Text != "" {
				parts = append(parts, selected.Text)
			}
		}
		answers[item.ID] = map[string][]string{"answers": parts}
	}
	if err := c.w.send(map[string]any{"id": q.id, "result": map[string]any{"answers": answers}}); err != nil {
		return err
	}
	q.prompt.Ready = nil
	return nil
}

func (q *codexQuestion) observe(c *codexProtocol, t *codexTurnEvents, frame codexFrame) error {
	if q.id == nil {
		return nil
	}
	if frame.Method == "serverRequest/resolved" {
		var resolved struct {
			ThreadID  string
			RequestID json.RawMessage
		}
		if json.Unmarshal(frame.Params, &resolved) == nil && resolved.ThreadID == t.thread && string(resolved.RequestID) == string(q.id) {
			if q.prompt.Ready != nil {
				q.close()
			} else {
				q.resolved = true
			}
		}
	}
	if frame.Method == "item/completed" {
		var event codexEvent
		if json.Unmarshal(frame.Params, &event) == nil && event.ThreadID == t.thread && event.TurnID == t.turn {
			item := event.Item
			if q.permission != nil && item.ID == q.request.ItemID {
				if q.prompt.Ready != nil {
					q.close()
					return nil
				}
				if q.resolved && !q.autoDeclined && q.decision == q.reject && item.Type == "commandExecution" && item.Status == "declined" &&
					item.Command == q.operation.command && item.CWD == q.operation.cwd {
					return q.recordReceived(c)
				}
			}
			if q.resolved && item.Type == "agentMessage" && item.Text != "" {
				return q.resumed(c)
			}
		}
	}
	if t.terminal != nil {
		if q.resolved && t.terminal.Status == "completed" {
			return q.resumed(c)
		}
		q.close()
	}
	return nil
}

func (q *codexQuestion) recordReceived(c *codexProtocol) error {
	if q.received {
		return nil
	}
	if err := q.prompt.Record(c.w.ctx, domain.NativeReceived); err != nil {
		return err
	}
	q.received = true
	return nil
}

func (q *codexQuestion) resumed(c *codexProtocol) error {
	defer q.close()
	if q.autoDeclined {
		return nil
	}
	if err := q.recordReceived(c); err != nil {
		return err
	}
	return q.prompt.Record(c.w.ctx, domain.NativeResumed)
}

func (q *codexQuestion) close() {
	if q.id != nil {
		q.prompt.Close()
		*q = codexQuestion{}
	}
}
