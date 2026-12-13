package provider

import (
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"

	"agentworkspace/internal/domain"
)

const acpVersion = 1
const acpJSONRPC = "2.0"

var errACPRejected = errors.New("ACP 提供方拒绝请求")

type acpConnection struct {
	w               *wire
	cancel          <-chan struct{}
	session         string
	model           string
	generation      string
	contextWindow   *domain.ContextWindowObservation
	promptUsage     json.RawMessage
	id              int
	text            strings.Builder
	accept          func() error
	accepted        bool
	activity        *activitySink
	openCodeModel   string
	expectedVersion string
	questions       acpQuestions
}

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
	u, err := url.Parse(req.MCPURL)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Fragment != "" || u.ForceQuery || u.RawQuery != "" ||
		!mcpLoopback(u.Hostname()) || req.MCPToken != req.ClaimToken ||
		strings.ContainsAny(req.MCPToken, "\r\n\x00") {
		return nil, domain.Invalid
	}
	var name string
	switch u.EscapedPath() {
	case domain.MemberMCPPath:
		name = domain.MemberMCPName
	case domain.VerifierMCPPath:
		name = domain.VerifierMCPName
	default:
		return nil, domain.Invalid
	}
	return &acpMCPServer{Type: "http", Name: name, URL: req.MCPURL,
		Headers: []acpHeader{{Name: "Authorization", Value: "Bearer " + req.MCPToken}}}, nil
}

type acpInitialization struct {
	protocolVersion int
	name, version   string
	httpMCP         bool
}

func (a *acpConnection) initialize(agentInfo bool) (acpInitialization, error) {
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
			"mcpCapabilities": &acpFields{"http": &result.httpMCP},
		},
	}
	if agentInfo {
		init["agentInfo"] = &acpFields{"name": &result.name, "version": &result.version}
	}
	err := a.call("initialize", params, init)
	return result, err
}

func (a *acpConnection) run(req domain.RunRequest, mcp *acpMCPServer) (adapterResult, error) {
	a.generation = req.ContextGeneration
	if req.OpenQuestion != nil {
		a.questions = acpQuestions{open: req.OpenQuestion, claim: req.ClaimToken, token: req.MCPToken}
		defer a.questions.close()
	}
	init, err := a.initialize(a.openCodeModel != "")
	if err != nil {
		return acpSetupError(err)
	}
	if init.protocolVersion == 0 {
		return adapterResult{}, protocolError
	}
	if init.protocolVersion != acpVersion {
		return adapterResult{state: domain.RunNotStarted, reason: "ACP 协议版本不兼容"}, domain.Unavailable
	}
	if a.openCodeModel != "" && (init.name != openCodeAdapterName || a.expectedVersion == "" || init.version != a.expectedVersion) {
		return acpConfigError("身份或版本与登记的 OpenCode 不一致")
	}
	setup := struct {
		CWD        string         `json:"cwd"`
		MCPServers []acpMCPServer `json:"mcpServers"`
	}{CWD: req.CWD, MCPServers: []acpMCPServer{}}
	if mcp != nil {
		if !init.httpMCP {
			return adapterResult{state: domain.RunNotStarted, reason: "ACP 提供方未声明 HTTP MCP 能力"}, domain.Unavailable
		}
		setup.MCPServers = append(setup.MCPServers, *mcp)
	}
	var session json.RawMessage
	if err := a.call("session/new", setup, &session); err != nil {
		return acpSetupError(err)
	}
	if err := (acpFields{"sessionId": &a.session}).UnmarshalJSON(session); err != nil || a.session == "" {
		return adapterResult{}, protocolError
	}
	if a.openCodeModel != "" {
		options, err := readACPConfig(session, true)
		if err != nil || selectACPConfig(options, "model").current != a.openCodeModel {
			return acpConfigError("没有选中登记的本地模型")
		}
		a.model = a.openCodeModel
	} else if req.Model != "" || req.ThinkingLevel != "" {
		if result, err := a.configure(req, session); result.state != "" || err != nil {
			return result, err
		}
	} else if a.generation != "" {
		a.observeModelConfig(session)
	}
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
	err = a.call("session/prompt", prompt, acpFields{"stopReason": &stopReason, "_meta": &promptMeta, "usage": &a.promptUsage})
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
		out.state = domain.RunSucceeded
	case "max_tokens", "max_turn_requests":
		out.state, out.reason = domain.RunTruncated, "ACP 提供方已达到本轮限制"
	case "refusal":
		out.state, out.reason = domain.RunFailed, "ACP 提供方拒绝继续本轮执行"
	case "cancelled":
		if a.cancel != nil {
			return adapterResult{}, protocolError
		}
		out.state = domain.RunAborted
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

func (a *acpConnection) call(method string, params any, result json.Unmarshaler) error {
	if cancelRequested(a.cancel) {
		return errAdapterCancelRequested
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
			} else if method == "session/prompt" && frame.Method == "$/cancel_request" && frame.ID == nil {
				err = a.cancelForm(frame)
			} else if frame.ID != nil {
				if q := a.questions.request; q != nil && q.requestID == acpRequestID(frame.ID) {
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

func (a *acpConnection) trailingFrame(raw json.RawMessage) error {
	frame, err := decodeACPFrame(raw)
	if err != nil {
		return err
	}
	if frame.Method == "" {
		return protocolError
	}
	return a.applyUpdate(frame, false)
}

func (a *acpConnection) applyUpdate(frame acpFrame, live bool) error {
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
			return a.activity.emit(domain.ProviderActivity{Phase: domain.LiveThinking})
		}
		return nil
	case "tool_call", "tool_call_update":
		if live {
			if a.cancel != nil && !cancelRequested(a.cancel) && acpParentMetadata(envelopeMeta) && acpParentMetadata(updateMeta) {
				if err := a.observeFormTool(kind, toolID, toolName, toolKind, toolStatus); err != nil {
					return err
				}
			}
			return a.publishTool(kind, toolID, toolName, toolKind, toolStatus, toolLocations, toolInput)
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
	if !a.accepted {
		if err := a.accept(); err != nil {
			return err
		}
		a.accepted = true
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

func (a *acpConnection) publishTool(updateKind string, rawID, rawName, rawKind, rawStatus, rawLocations, rawInput json.RawMessage) error {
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
		}
	} else if tool == domain.LiveRead || tool == domain.LiveEdit {
		var locations []struct{ Path string }
		if len(rawLocations) <= 4096 && json.Unmarshal(rawLocations, &locations) == nil && len(locations) == 1 {
			details.Summary = a.activity.fileSummary(locations[0].Path)
		}
	}
	return a.activity.tool(id, tool, state, details)
}

func (a *acpConnection) replyToRequest(frame acpFrame) error {
	reply := map[string]any{"jsonrpc": acpJSONRPC, "id": frame.ID}
	if frame.Method == "session/request_permission" && a.session != "" {
		var params struct {
			SessionID string `json:"sessionId"`
			Options   []struct {
				ID   string `json:"optionId"`
				Kind string `json:"kind"`
			} `json:"options"`
		}
		if json.Unmarshal(frame.Params, &params) == nil && params.SessionID == a.session {
			if a.cancel == nil {
				reply["result"] = map[string]any{"outcome": map[string]string{"outcome": "cancelled"}}
				return a.w.send(reply)
			}
			for _, option := range params.Options {
				if option.Kind == "reject_once" && option.ID != "" {
					reply["result"] = map[string]any{"outcome": map[string]string{"outcome": "selected", "optionId": option.ID}}
					return a.w.send(reply)
				}
			}
		}
	}
	reply["error"] = map[string]any{"code": -32601, "message": "ACP 客户端请求未获授权"}
	return a.w.send(reply)
}
