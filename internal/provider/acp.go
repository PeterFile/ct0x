package provider

import (
	"encoding/json"
	"errors"
	"strconv"

	"agentworkspace/internal/domain"
)

const acpVersion = 1
const acpJSONRPC = "2.0"

var errACPRejected = errors.New("ACP 提供方拒绝请求")

type acpRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

type acpFrame struct {
	JSONRPC string
	ID      json.RawMessage
	Method  string
	Params  json.RawMessage
	Result  json.RawMessage
	Error   json.RawMessage
}

type acpFields map[string]any

func (fields acpFields) UnmarshalJSON(raw []byte) error {
	if string(raw) == "null" {
		return nil
	}
	return decodeExactJSONObject(raw, fields, true)
}

type acpText struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type acpHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type acpMCPServer struct {
	Type    string      `json:"type"`
	Name    string      `json:"name"`
	URL     string      `json:"url"`
	Headers []acpHeader `json:"headers"`
}

func acpLoopbackMCP(req domain.RunRequest) (*acpMCPServer, error) {
	if _, err := memberMCPBinding(req.MCPURL, req.MCPToken); err != nil || req.MCPToken != req.ClaimToken {
		return nil, domain.Invalid
	}
	return &acpMCPServer{Type: "http", Name: domain.MemberMCPName, URL: req.MCPURL,
		Headers: []acpHeader{{Name: "Authorization", Value: "Bearer " + req.MCPToken}}}, nil
}

type acpInitialization struct {
	protocolVersion int
	name, version   string
	httpMCP         bool
	loadSession     bool
	resume          *struct{}
}

func (init acpInitialization) resumeMethod() string {
	switch {
	case init.resume != nil:
		return "session/resume"
	case init.loadSession:
		return "session/load"
	default:
		return ""
	}
}

func (a *acpDriver) initialize(agentInfo bool) (acpInitialization, error) {
	params := struct {
		ProtocolVersion    int            `json:"protocolVersion"`
		ClientCapabilities map[string]any `json:"clientCapabilities"`
	}{ProtocolVersion: acpVersion, ClientCapabilities: map[string]any{}}
	if a.questions.open != nil {
		params.ClientCapabilities["elicitation"] = map[string]struct{}{"form": {}}
	}
	var result acpInitialization
	init := acpFields{
		"protocolVersion": &result.protocolVersion,
		"agentCapabilities": &acpFields{
			"mcpCapabilities":     &acpFields{"http": &result.httpMCP},
			"loadSession":         &result.loadSession,
			"sessionCapabilities": &acpFields{"resume": &result.resume},
		},
	}
	if agentInfo {
		init["agentInfo"] = &acpFields{"name": &result.name, "version": &result.version}
	}
	err := a.call("initialize", params, init)
	return result, err
}

func acpSessionID(raw json.RawMessage, fallback string) (string, error) {
	var id json.RawMessage
	if decodeExactJSONObject(raw, acpFields{"sessionId": &id}, true) != nil {
		return "", protocolError
	}
	if id == nil {
		return fallback, nil
	}
	var value string
	if json.Unmarshal(id, &value) != nil || !nativeID.MatchString(value) {
		return "", protocolError
	}
	return value, nil
}

func (a *acpDriver) prompt(req domain.RunRequest) (adapterResult, error) {
	a.w.captureSession()
	prompt := struct {
		SessionID string    `json:"sessionId"`
		Prompt    []acpText `json:"prompt"`
	}{SessionID: a.session}
	if req.SystemPrompt != "" {
		prompt.Prompt = append(prompt.Prompt, acpText{Type: "text", Text: req.SystemPrompt})
	}
	prompt.Prompt = append(prompt.Prompt, acpText{Type: "text", Text: req.Prompt})
	var stopReason string
	var promptMeta json.RawMessage
	err := a.call("session/prompt", prompt, acpFields{"stopReason": &stopReason, "_meta": &promptMeta, "usage": &a.promptUsage})
	if errors.Is(err, errAdapterCancelRequested) {
		return adapterResult{state: domain.RunAborted}, nil
	}
	if err != nil {
		return adapterResult{}, err
	}
	out := adapterResult{accepted: true}
	if len(promptMeta) > 0 && string(promptMeta) != "null" {
		var applied *bool
		if (acpFields{"promptCacheKeyApplied": &applied}).UnmarshalJSON(promptMeta) != nil {
			return adapterResult{}, protocolError
		}
		out.promptCacheKeyApplied = applied
		if !acpParentMetadata(promptMeta) {
			a.promptUsage = nil
		}
	}
	switch stopReason {
	case "end_turn":
		if acpParentMetadata(promptMeta) {
			if err := a.resumeForm(); err != nil {
				return adapterResult{}, err
			}
		}
		if a.blocked {
			out.state, out.reason = domain.RunFailed, approvalBlocked
		} else {
			out.state = domain.RunSucceeded
		}
	case "max_tokens", "max_turn_requests":
		out.state, out.reason = domain.RunTruncated, "ACP 提供方已达到本轮限制"
	case "refusal":
		out.state, out.reason = domain.RunFailed, "ACP 提供方拒绝继续本轮执行"
	case "cancelled":
		switch req := a.questions.request; {
		case a.cancel == nil:
			out.state = domain.RunAborted
		case !acpParentMetadata(promptMeta):
			return adapterResult{}, protocolError
		case a.blocked:
			out.state, out.reason = domain.RunFailed, approvalBlocked
		case req != nil && req.permission != nil && req.stage == domain.NativeReceived && req.permission.chosen == req.permission.reject:
			out.state, out.reason = domain.RunFailed, "你已拒绝本次命令，Agent 已结束本轮工作。"
		default:
			return adapterResult{}, protocolError
		}
	default:
		return adapterResult{}, protocolError
	}
	return out, nil
}

func acpSetupError(err error) (adapterResult, error) {
	switch {
	case errors.Is(err, errAdapterCancelRequested):
		return adapterResult{state: domain.RunAborted}, nil
	case errors.Is(err, errACPRejected):
		return adapterResult{state: domain.RunNotStarted, reason: err.Error()}, err
	default:
		return adapterResult{}, err
	}
}

func (a *acpDriver) call(method string, params any, result json.Unmarshaler) error {
	if cancelRequested(a.cancel) {
		return errAdapterCancelRequested
	}
	if method == a.spec.CompactMethod {
		if err := a.w.ctx.Err(); err != nil {
			return err
		}
		a.compactionAttempted = true
	}
	a.id++
	if err := a.w.send(acpRequest{JSONRPC: acpJSONRPC, ID: a.id, Method: method, Params: params}); err != nil {
		return err
	}
	for {
		raw, err := a.nextFrame()
		if errors.Is(err, errAdapterCancelRequested) && method == "session/prompt" {
			a.questions.close()
			params := map[string]string{"sessionId": a.session}
			if err := a.w.send(acpRequest{JSONRPC: acpJSONRPC, Method: "session/cancel", Params: params}); err != nil {
				return err
			}
			a.cancel = nil
			continue
		}
		if err != nil {
			return err
		}
		frame, err := decodeACPFrame(raw)
		if err != nil {
			return err
		}
		if frame.Method != "" {
			if method == "session/prompt" && frame.Method == "elicitation/create" && frame.ID != nil {
				err = a.openForm(frame)
			} else if method == "session/prompt" && frame.Method == "session/request_permission" && frame.ID != nil {
				err = a.openPermission(frame)
			} else if method == "session/prompt" && frame.Method == "$/cancel_request" && frame.ID == nil {
				err = a.cancelForm(frame)
			} else if frame.ID != nil {
				if q := a.questions.request; q != nil && q.requestID == rpcRequestID(frame.ID) {
					return protocolError
				}
				err = a.replyToRequest(frame)
			} else if method == "session/prompt" {
				err = a.applyUpdate(frame, true)
			}
			if err != nil {
				return err
			}
			continue
		}
		if string(frame.ID) != strconv.Itoa(a.id) || frame.Params != nil {
			return protocolError
		}
		if frame.Error != nil {
			var code *int
			var message *string
			fields := acpFields{"code": &code, "message": &message}
			if fields.UnmarshalJSON(frame.Error) != nil || code == nil || message == nil {
				return protocolError
			}
			return errACPRejected
		}
		if frame.Result == nil {
			return protocolError
		}
		if a.session != "" {
			id, err := acpSessionID(frame.Result, a.session)
			if err != nil || id != a.session {
				return protocolError
			}
		}
		return result.UnmarshalJSON(frame.Result)
	}
}

func decodeACPFrame(raw json.RawMessage) (acpFrame, error) {
	var frame acpFrame
	fields := acpFields{
		"jsonrpc": &frame.JSONRPC,
		"id":      &frame.ID,
		"method":  &frame.Method,
		"params":  &frame.Params,
		"result":  &frame.Result,
		"error":   &frame.Error,
	}
	if fields.UnmarshalJSON(raw) != nil || frame.JSONRPC != acpJSONRPC ||
		(frame.Result != nil && frame.Error != nil) ||
		(frame.Method != "" && (frame.Error != nil || frame.Result != nil)) {
		return acpFrame{}, protocolError
	}
	return frame, nil
}

func (a *acpDriver) trailingFrame(raw json.RawMessage) error {
	frame, err := decodeACPFrame(raw)
	if err != nil {
		return err
	}
	if frame.Method == "" {
		return protocolError
	}
	return a.applyUpdate(frame, false)
}

func (a *acpDriver) applyUpdate(frame acpFrame, live bool) error {
	if frame.Method != "session/update" || frame.ID != nil || a.session == "" {
		return nil
	}
	var sessionID, kind string
	var content, toolID, toolName, toolKind, toolStatus, toolLocations, toolInput, update, envelopeMeta, updateMeta json.RawMessage
	fields := acpFields{
		"sessionId": &sessionID,
		"update":    &update,
		"_meta":     &envelopeMeta,
	}
	updateFields := acpFields{
		"sessionUpdate": &kind,
		"content":       &content,
		"toolCallId":    &toolID,
		"name":          &toolName,
		"kind":          &toolKind,
		"status":        &toolStatus,
		"locations":     &toolLocations,
		"rawInput":      &toolInput,
		"_meta":         &updateMeta,
	}
	if fields.UnmarshalJSON(frame.Params) != nil || sessionID == "" ||
		updateFields.UnmarshalJSON(update) != nil || kind == "" {
		return protocolError
	}
	if sessionID != a.session {
		return nil
	}
	switch kind {
	case "usage_update", "config_option_update":
		if a.generation != "" && acpParentMetadata(envelopeMeta) && acpParentMetadata(updateMeta) {
			if kind == "usage_update" {
				a.observeContextWindow(update)
			} else {
				a.observeModelConfig(update)
			}
		}
		return nil
	case "agent_thought_chunk":
		if live {
			var summary string
			if len(content) > 0 {
				var contentType string
				var chunk *string
				if decodeExactJSONObject(content, acpFields{"type": &contentType, "text": &chunk}, true) == nil && contentType == "text" && chunk != nil {
					summary = *chunk
				}
			}
			return a.activity.emit(domain.ProviderActivity{Phase: domain.LiveThinking, PhaseSummary: summary})
		}
		return nil
	case "tool_call", "tool_call_update":
		if live {
			if a.cancel != nil && !cancelRequested(a.cancel) && acpParentMetadata(envelopeMeta) && acpParentMetadata(updateMeta) {
				if err := a.observeFormTool(kind, toolID, toolName, toolKind, toolStatus, toolInput); err != nil {
					return err
				}
			}
			return a.publishTool(kind, toolID, toolName, toolKind, toolStatus, toolLocations, toolInput, content)
		}
		return nil
	case "agent_message_chunk":
	default:
		return nil
	}
	var contentType string
	var chunk *string
	contentFields := acpFields{"type": &contentType, "text": &chunk}
	if decodeExactJSONObject(content, contentFields, true) != nil || contentType == "" {
		return protocolError
	}
	if contentType != "text" {
		return nil
	}
	if chunk == nil || a.text.Len()+len(*chunk) > maxWireFrame {
		return protocolError
	}
	if err := a.accept(); err != nil {
		return err
	}
	a.text.WriteString(*chunk)
	if live && *chunk != "" {
		if acpParentMetadata(envelopeMeta) && acpParentMetadata(updateMeta) {
			if err := a.resumeForm(); err != nil {
				return err
			}
		}
		return a.activity.emit(domain.ProviderActivity{Text: *chunk, Phase: domain.LiveResponding})
	}
	return nil
}

func (a *acpDriver) publishTool(updateKind string, rawID, rawName, rawKind, rawStatus, rawLocations, rawInput, rawContent json.RawMessage) error {
	var id, kind, status string
	if json.Unmarshal(rawID, &id) != nil || (rawStatus != nil && json.Unmarshal(rawStatus, &status) != nil) {
		return nil
	}
	if rawKind != nil && json.Unmarshal(rawKind, &kind) != nil {
		return nil
	}
	var tool domain.LiveToolKind
	switch kind {
	case "read", "search":
		tool = domain.LiveRead
	case "edit", "delete", "move":
		tool = domain.LiveEdit
	case "execute":
		tool = domain.LiveCommand
	case "":
		if updateKind == "tool_call" {
			tool = domain.LiveTool
		}
	default:
		tool = domain.LiveTool
	}
	if status == "" && updateKind == "tool_call" {
		status = "pending"
	}
	var state domain.LiveToolState
	switch status {
	case "pending":
		state = domain.LiveToolPending
	case "in_progress":
		state = domain.LiveToolRunning
	case "completed":
		state = domain.LiveToolSucceeded
	case "failed":
		state = domain.LiveToolFailed
	default:
		return nil
	}
	var details domain.LiveToolDetails
	if rawName != nil {
		_ = json.Unmarshal(rawName, &details.Name)
	}
	if tool == domain.LiveCommand {
		var input struct{ Command string }
		if len(rawInput) <= 4096 && json.Unmarshal(rawInput, &input) == nil {
			details.Summary = commandActivitySummary(input.Command)
			details.Detail = traceCommandDetail(input.Command)
		}
	} else if tool == domain.LiveRead || tool == domain.LiveEdit {
		var locations []struct{ Path string }
		if len(rawLocations) <= 4096 && json.Unmarshal(rawLocations, &locations) == nil && len(locations) == 1 {
			details.Summary = a.activity.fileSummary(locations[0].Path)
			details.Detail = details.Summary
		}
	}
	if state == domain.LiveToolFailed && len(rawContent) > 0 {
		details.Error = traceErrorText(rawContent, nil)
	}
	return a.activity.tool(id, tool, state, details)
}

func (a *acpDriver) replyToRequest(frame acpFrame) error {
	reply := map[string]any{"jsonrpc": acpJSONRPC, "id": frame.ID}
	reply["error"] = map[string]any{"code": -32601, "message": "ACP 客户端请求未获授权"}
	return a.w.send(reply)
}
