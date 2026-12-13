package provider

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"strconv"
	"strings"

	"agentworkspace/internal/domain"
)

type acpQuestions struct {
	open         domain.OpenQuestion
	tools        map[string]bool
	seen         map[string][sha256.Size]byte
	request      *acpQuestion
	claim, token string
}

type acpQuestion struct {
	id              json.RawMessage
	requestID, tool string
	form            acpForm
	prompt          domain.NativePrompt
	stage           domain.NativeReplyState
}

func (q *acpQuestions) close() {
	if q.request != nil {
		q.request.prompt.Close()
		q.request = nil
	}
}

func acpRequestID(id json.RawMessage) string {
	if len(id) == 0 || len(id) > 512 || bytes.Equal(id, []byte("null")) {
		return ""
	}
	var text string
	if json.Unmarshal(id, &text) == nil && strings.TrimSpace(text) != "" {
		return "s:" + text
	}
	var num int64
	if json.Unmarshal(id, &num) == nil {
		return "n:" + strconv.FormatInt(num, 10)
	}
	return ""
}

func (a *acpConnection) nextFrame() (json.RawMessage, error) {
	for a.questions.request != nil && a.questions.request.stage == "" {
		var raw json.RawMessage
		var ok bool
		select {
		case <-a.w.ctx.Done():
			return nil, a.w.ctx.Err()
		case <-a.cancel:
			return nil, errAdapterCancelRequested
		case raw, ok = <-a.w.incoming:
		case <-a.questions.request.prompt.Ready:
			if cancelRequested(a.cancel) {
				return nil, errAdapterCancelRequested
			}
			select {
			case raw, ok = <-a.w.incoming:
			default:
				if err := a.answerForm(); err != nil {
					return nil, err
				}
				continue
			}
		}
		if !ok {
			return nil, protocolError
		}
		return raw, nil
	}
	return a.w.next(a.cancel)
}

func (a *acpConnection) formResult(id json.RawMessage, action string, content map[string]any) error {
	result := map[string]any{"action": action}
	if content != nil {
		result["content"] = content
	}
	return a.w.send(map[string]any{"jsonrpc": acpJSONRPC, "id": id, "result": result})
}

func (a *acpConnection) openForm(frame acpFrame) error {
	q := &a.questions
	id := acpRequestID(frame.ID)
	if id == "" {
		return protocolError
	}
	digest := sha256.Sum256(frame.Params)
	if previous, ok := q.seen[id]; ok {
		if previous != digest {
			return protocolError
		}
		return nil
	}
	if q.seen == nil {
		q.seen = make(map[string][sha256.Size]byte)
	}
	if len(q.seen) >= 256 {
		return protocolError
	}
	q.seen[id] = digest
	var session, mode, message, tool string
	var toolID json.RawMessage
	var schema json.RawMessage
	params := acpFields{"sessionId": &session, "mode": &mode, "message": &message, "toolCallId": &toolID, "requestedSchema": &schema}
	unsupported := func() error {
		return a.w.send(map[string]any{"jsonrpc": acpJSONRPC, "id": frame.ID, "error": map[string]any{"code": -32602, "message": "无法使用该表单，请改用已获授权的平台提问"}})
	}
	if q.open == nil || a.cancel == nil || cancelRequested(a.cancel) || !nativeID.MatchString(a.session) || len(frame.Params) > 256<<10 {
		return unsupported()
	}
	if decodeExactJSONObject(frame.Params, params, false) != nil || session != a.session || mode != "form" {
		return unsupported()
	}
	if toolID != nil && (json.Unmarshal(toolID, &tool) != nil || tool == "" || !q.tools[tool]) {
		return unsupported()
	}
	for _, secret := range []string{q.claim, q.token} {
		if secret != "" && (strings.Contains(session, secret) || bytes.Contains(frame.Params, []byte(secret))) {
			return unsupported()
		}
	}
	form, err := readACPForm(schema, message)
	if err != nil {
		return unsupported()
	}
	if q.request != nil {
		if q.request.stage != domain.NativeReceived {
			return unsupported()
		}
		if err := a.resumeForm(); err != nil {
			return err
		}
	}
	if !a.accepted {
		if err := a.accept(); err != nil {
			return err
		}
		a.accepted = true
	}
	question := domain.NativeQuestion{NativeSessionID: session, Text: form.message, Key: "acp:" + id}
	if end, ok := a.w.ctx.Deadline(); ok {
		question.ExpiresAt = &end
	}
	for _, field := range form.fields {
		if len(field.values) > 0 {
			question.Items = append(question.Items, field.question)
		}
	}
	if question.Text == "Questions" {
		question.Text = "请回答以下问题"
		if len(question.Items) == 1 {
			question.Text = question.Items[0].Text
		}
	}
	prompt, err := q.open(a.w.ctx, question)
	if err != nil {
		return unsupported()
	}
	delete(q.tools, tool)
	q.request = &acpQuestion{id: frame.ID, requestID: id, tool: tool, form: form, prompt: prompt}
	return nil
}

func (a *acpConnection) answerForm() error {
	req := a.questions.request
	if a.w.ctx.Err() != nil {
		return a.w.ctx.Err()
	}
	if cancelRequested(a.cancel) {
		return errAdapterCancelRequested
	}
	answer, err := req.prompt.Claim(a.w.ctx)
	if err != nil {
		a.questions.close()
		return a.formResult(req.id, "cancel", nil)
	}
	if cancelRequested(a.cancel) || a.w.ctx.Err() != nil {
		a.questions.close()
		return errAdapterCancelRequested
	}
	content, err := req.form.answer(answer)
	if err != nil {
		a.questions.close()
		return a.formResult(req.id, "cancel", nil)
	}
	if err := a.formResult(req.id, "accept", content); err != nil {
		return err
	}
	if req.tool == "" {
		a.questions.close()
	} else {
		req.stage = domain.NativeSending
	}
	return nil
}

func (a *acpConnection) cancelForm(frame acpFrame) error {
	req := a.questions.request
	if req == nil {
		return nil
	}
	var id json.RawMessage
	if (acpFields{"requestId": &id}).UnmarshalJSON(frame.Params) != nil || acpRequestID(id) != req.requestID {
		return nil
	}
	a.questions.close()
	if req.stage == "" {
		return a.formResult(req.id, "cancel", nil)
	}
	return nil
}

func (a *acpConnection) observeFormTool(kind string, rawID, rawName, rawKind, rawStatus json.RawMessage) error {
	q := &a.questions
	if q.open == nil {
		return nil
	}
	var id, name, status string
	if json.Unmarshal(rawID, &id) != nil || id == "" || len(id) > 512 {
		return nil
	}
	if rawStatus != nil && json.Unmarshal(rawStatus, &status) != nil {
		return nil
	}
	if kind == "tool_call" && (status == "" || status == "pending" || status == "in_progress") {
		var toolKind string
		if json.Unmarshal(rawName, &name) != nil || name != "question" || rawKind != nil && (json.Unmarshal(rawKind, &toolKind) != nil || toolKind != "other") {
			delete(q.tools, id)
			if q.request != nil && q.request.tool == id {
				q.close()
			}
			return nil
		}
		if q.tools == nil {
			q.tools = make(map[string]bool)
		}
		if len(q.tools) < 256 {
			q.tools[id] = true
		}
		return nil
	}
	if status != "completed" && status != "failed" {
		return nil
	}
	delete(q.tools, id)
	req := q.request
	if req == nil || req.tool != id {
		return nil
	}
	if status == "failed" || req.stage == "" {
		q.close()
		return nil
	}
	if req.stage == domain.NativeSending {
		if err := req.prompt.Record(a.w.ctx, domain.NativeReceived); err != nil {
			return err
		}
		req.stage = domain.NativeReceived
	}
	return nil
}

func (a *acpConnection) resumeForm() error {
	req := a.questions.request
	if req == nil || req.stage != domain.NativeReceived || a.cancel == nil || cancelRequested(a.cancel) {
		return nil
	}
	defer a.questions.close()
	return req.prompt.Record(a.w.ctx, domain.NativeResumed)
}
