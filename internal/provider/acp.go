package provider

import (
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

const acpVersion = 1
const acpJSONRPC = "2.0"

var errACPRejected = errors.New("ACP 提供方拒绝请求")

type acpConnection struct {
	w       *wire
	cancel  <-chan struct{}
	session string
	id      int
}

type acpRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

type acpFrame struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	Result  json.RawMessage `json:"result"`
	Error   json.RawMessage `json:"error"`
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

func runACP(w *wire, req domain.RunRequest, mcp *acpMCPServer, cancel <-chan struct{}, accept func() error) (adapterResult, error) {
	a := acpConnection{w: w, cancel: cancel}
	var init struct {
		ProtocolVersion   int `json:"protocolVersion"`
		AgentCapabilities struct {
			MCP struct {
				HTTP bool `json:"http"`
			} `json:"mcpCapabilities"`
		} `json:"agentCapabilities"`
	}
	params := struct {
		ProtocolVersion    int      `json:"protocolVersion"`
		ClientCapabilities struct{} `json:"clientCapabilities"`
	}{ProtocolVersion: acpVersion}
	if err := a.call("initialize", params, &init, nil); err != nil {
		return acpSetupError(err)
	}
	if init.ProtocolVersion == 0 {
		return adapterResult{}, protocolError
	}
	if init.ProtocolVersion != acpVersion {
		return adapterResult{state: domain.RunNotStarted, reason: "ACP 协议版本不兼容"}, domain.Unavailable
	}
	setup := struct {
		CWD        string         `json:"cwd"`
		MCPServers []acpMCPServer `json:"mcpServers"`
	}{CWD: req.CWD, MCPServers: []acpMCPServer{}}
	if mcp != nil {
		if !init.AgentCapabilities.MCP.HTTP {
			return adapterResult{state: domain.RunNotStarted, reason: "ACP 提供方未声明 HTTP MCP 能力"}, domain.Unavailable
		}
		setup.MCPServers = append(setup.MCPServers, *mcp)
	}
	var session struct {
		ID string `json:"sessionId"`
	}
	if err := a.call("session/new", setup, &session, nil); err != nil {
		return acpSetupError(err)
	}
	if session.ID == "" {
		return adapterResult{}, protocolError
	}
	a.session = session.ID
	prompt := struct {
		SessionID string    `json:"sessionId"`
		Prompt    []acpText `json:"prompt"`
	}{SessionID: a.session}
	if req.SystemPrompt != "" {
		prompt.Prompt = append(prompt.Prompt, acpText{Type: "text", Text: req.SystemPrompt})
	}
	prompt.Prompt = append(prompt.Prompt, acpText{Type: "text", Text: req.Prompt})
	var answer struct {
		StopReason string `json:"stopReason"`
	}
	var text strings.Builder
	accepted := false
	err := a.call("session/prompt", prompt, &answer, func(raw json.RawMessage) error {
		var params struct {
			SessionID string `json:"sessionId"`
			Update    struct {
				Kind    string `json:"sessionUpdate"`
				Content struct {
					Type string  `json:"type"`
					Text *string `json:"text"`
				} `json:"content"`
			} `json:"update"`
		}
		if json.Unmarshal(raw, &params) != nil || params.SessionID == "" || params.Update.Kind == "" {
			return protocolError
		}
		if params.SessionID != a.session || params.Update.Kind != "agent_message_chunk" || params.Update.Content.Type != "text" {
			return nil
		}
		chunk := params.Update.Content.Text
		if chunk == nil || text.Len()+len(*chunk) > maxWireFrame {
			return protocolError
		}
		if !accepted {
			if err := accept(); err != nil {
				return err
			}
			accepted = true
		}
		text.WriteString(*chunk)
		return nil
	})
	if errors.Is(err, errAdapterCancelRequested) {
		return adapterResult{state: domain.RunAborted}, nil
	}
	if err != nil {
		return adapterResult{}, err
	}
	out := adapterResult{accepted: true, text: text.String()}
	switch answer.StopReason {
	case "end_turn":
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

func (a *acpConnection) call(method string, params, result any, update func(json.RawMessage) error) error {
	if cancelRequested(a.cancel) {
		return errAdapterCancelRequested
	}
	a.id++
	if err := a.w.send(acpRequest{JSONRPC: acpJSONRPC, ID: a.id, Method: method, Params: params}); err != nil {
		return err
	}
	for {
		raw, err := a.w.next(a.cancel)
		if errors.Is(err, errAdapterCancelRequested) && method == "session/prompt" {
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
		var frame acpFrame
		if !utf8.Valid(raw) || json.Unmarshal(raw, &frame) != nil || frame.JSONRPC != acpJSONRPC {
			return protocolError
		}
		if frame.Method != "" {
			if frame.Error != nil || frame.Result != nil {
				return protocolError
			}
			if frame.ID != nil {
				if err := a.replyToRequest(frame); err != nil {
					return err
				}
			} else if frame.Method == "session/update" && update != nil {
				if err := update(frame.Params); err != nil {
					return err
				}
			}
			continue
		}
		if string(frame.ID) != strconv.Itoa(a.id) || frame.Params != nil {
			return protocolError
		}
		if frame.Error != nil {
			var fault struct {
				Code    *int    `json:"code"`
				Message *string `json:"message"`
			}
			if frame.Result != nil || json.Unmarshal(frame.Error, &fault) != nil || fault.Code == nil || fault.Message == nil {
				return protocolError
			}
			return errACPRejected
		}
		if json.Unmarshal(frame.Result, result) != nil {
			return protocolError
		}
		return nil
	}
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
