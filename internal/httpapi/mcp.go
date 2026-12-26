package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"agentworkspace/internal/domain"
)

type rpcRequest struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type toolParams struct {
	Name      domain.ToolName            `json:"name"`
	Arguments json.RawMessage            `json:"arguments"`
	Meta      map[string]json.RawMessage `json:"_meta,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResult struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func memberMCP(s domain.Service) http.HandlerFunc {
	const name = domain.MemberMCPName
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != domain.MemberMCPPath || r.URL.RawQuery != "" || r.URL.ForceQuery {
			writeProblem(w, domain.Invalid)
			return
		}
		auth := r.Header.Values("Authorization")
		if len(auth) != 1 {
			mcpUnauthorized(w, name)
			return
		}
		scheme, token, ok := strings.Cut(auth[0], " ")
		if !ok || !strings.EqualFold(scheme, "bearer") || !validKey(token) {
			mcpUnauthorized(w, name)
			return
		}
		identity, err := s.AuthenticateMember(r.Context(), token)
		if err != nil {
			if errors.Is(err, domain.Unauthorized) {
				mcpUnauthorized(w, name)
				return
			}
			writeProblem(w, err)
			return
		}
		versions := r.Header.Values("MCP-Protocol-Version")
		if len(versions) > 1 || len(versions) == 1 && versions[0] != domain.MemberMCPVersion {
			writeProblem(w, domain.Invalid)
			return
		}
		if !mcpAccepts(r.Header) {
			WriteError(w, http.StatusNotAcceptable, "invalid", "Accept 必须支持 application/json 和 text/event-stream")
			return
		}
		body, ok := readBody(w, r, true)
		if !ok {
			return
		}
		var call rpcRequest
		if !json.Valid(body) {
			writeRPCError(w, 400, nil, -32700, "JSON-RPC 请求无法解析")
			return
		}
		if !decodeObject(body, &call, false) || call.Version != "2.0" || call.Method == "" || !validRPCID(call.ID) {
			writeRPCError(w, 400, nil, -32600, "JSON-RPC 请求格式无效")
			return
		}
		if len(call.ID) == 0 {
			switch call.Method {
			case "notifications/initialized", "notifications/cancelled", "notifications/roots/list_changed":
				w.WriteHeader(http.StatusAccepted)
			default:
				writeRPCError(w, 400, nil, -32600, "此请求需要有效的 JSON-RPC id")
			}
			return
		}
		deliveryCtx := context.WithoutCancel(r.Context())
		observe := func() { s.ObserveMCP(deliveryCtx, identity) }
		switch call.Method {
		case "initialize":
			var params struct {
				ProtocolVersion string                     `json:"protocolVersion"`
				Capabilities    map[string]json.RawMessage `json:"capabilities"`
				ClientInfo      struct {
					Name    string `json:"name"`
					Title   string `json:"title,omitempty"`
					Version string `json:"version"`
				} `json:"clientInfo"`
			}
			if !DecodeStrictJSONObject(call.Params, &params) || params.ProtocolVersion == "" || params.Capabilities == nil || params.ClientInfo.Name == "" || params.ClientInfo.Version == "" {
				writeRPCError(w, 200, call.ID, -32602, "初始化参数无效")
				return
			}
			writeRPCResult(w, call.ID, map[string]any{
				"protocolVersion": domain.MemberMCPVersion,
				"capabilities":    map[string]any{"tools": struct{}{}},
				"serverInfo":      map[string]string{"name": name, "version": "1.0.0"},
			}, observe)
		case "ping", "tools/list":
			var params struct {
				Meta map[string]json.RawMessage `json:"_meta"`
			}
			if len(call.Params) != 0 && !DecodeStrictJSONObject(call.Params, &params) {
				writeRPCError(w, 200, call.ID, -32602, "请求参数无效")
				return
			}
			if call.Method == "ping" {
				writeRPCResult(w, call.ID, struct{}{}, observe)
				return
			}
			names, err := s.ListMemberTools(r.Context(), identity)
			if err != nil {
				writeProblem(w, err)
				return
			}
			type listedTool struct {
				Name        domain.ToolName `json:"name"`
				Schema      toolSchema      `json:"inputSchema"`
				Annotations map[string]bool `json:"annotations,omitempty"`
			}
			tools := make([]listedTool, 0, len(names)+1)
			for _, tool := range memberTools {
				if slices.Contains(names, tool.Name) {
					tools = append(tools, listedTool{Name: tool.Name, Schema: tool.CatalogSchema})
				}
			}
			tools = append(tools, listedTool{Name: guideTool.Name, Schema: guideTool.CatalogSchema, Annotations: map[string]bool{"readOnlyHint": true}})
			writeRPCResult(w, call.ID, struct {
				Tools []listedTool `json:"tools"`
			}{tools}, observe)
		case "tools/call":
			var params toolParams
			if !decodeObject(call.Params, &params, false) {
				writeRPCError(w, 200, call.ID, -32602, "tools/call 的 params 必须是有效的 JSON 对象，包含必填字段 name 及可选对象 arguments")
				return
			}
			if params.Name == guideTool.Name {
				guide, err := readToolGuide(r.Context(), s, identity, params.Arguments)
				writeToolResult(w, call.ID, guide, err, observe)
				return
			}
			for _, tool := range memberTools {
				if tool.Name != params.Name {
					continue
				}
				args := params.Arguments
				if len(args) == 0 {
					args = json.RawMessage("{}")
				}
				input, decodeErr := tool.decode(args)
				if decodeErr != nil {
					writeRPCError(w, 200, call.ID, -32602, decodeErr.Error())
					return
				}
				read, isSkill := input.(skillRead)
				if isSkill {
					input = read.ToolLoadSkillInput
				}
				result, err := s.CallMemberTool(r.Context(), identity, domain.MemberCall{
					Name: tool.Name, Input: input, PayloadSHA256: canonicalSHA(input),
				})
				if skill, ok := result.(domain.ToolLoadSkillResult); ok && err == nil {
					result, err = skillPage(skill, read.Offset)
				}
				writeToolResult(w, call.ID, result, err, observe)
				return
			}
			writeRPCError(w, 200, call.ID, -32602, "参数 name 不是有效的成员工具名，请先调用 tools/list 查看当前可用工具")
		default:
			writeRPCError(w, 200, call.ID, -32601, "此 JSON-RPC 方法不可用")
		}
	}
}

func mcpUnauthorized(w http.ResponseWriter, name string) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="`+name+`"`)
	writeProblem(w, domain.Unauthorized)
}

func validRPCID(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	if len(raw) > 770 {
		return false
	}
	if raw[0] == '"' {
		var id string
		return json.Unmarshal(raw, &id) == nil && len(id) <= 128
	}
	return raw[0] == '-' || raw[0] >= '0' && raw[0] <= '9'
}

func mcpAccepts(headers http.Header) bool {
	var jsonType, streamType bool
	for _, line := range headers.Values("Accept") {
		for _, part := range strings.Split(line, ",") {
			kind, params, err := mime.ParseMediaType(part)
			if err != nil {
				continue
			}
			if raw, ok := params["q"]; ok {
				q, err := strconv.ParseFloat(raw, 64)
				if err != nil || !(q > 0 && q <= 1) {
					continue
				}
			}
			jsonType = jsonType || kind == "application/json"
			streamType = streamType || kind == "text/event-stream"
		}
	}
	return jsonType && streamType
}

func writeRPCError(w http.ResponseWriter, status int, id json.RawMessage, code int, message string) {
	WriteJSON(w, status, rpcResult{Version: "2.0", ID: id, Error: &rpcError{code, message}})
}

func writeRPCResult(w http.ResponseWriter, id json.RawMessage, result any, observe func()) {
	if writeJSON(w, http.StatusOK, rpcResult{Version: "2.0", ID: id, Result: result}) && observe != nil {
		observe()
	}
}

func writeToolResult(w http.ResponseWriter, id json.RawMessage, result any, err error, observe func()) {
	var payload any = result
	if err != nil {
		problem := resolveProblem(err)
		problem.NativeReview = nil
		if problem.Code == domain.Invalid {
			writeRPCError(w, http.StatusOK, id, -32602, problem.Message)
			return
		}
		payload = problem
		observe = nil
	}
	body, encodeErr := domain.MarshalMCPToolPayload(payload)
	if encodeErr != nil {
		writeRPCError(w, http.StatusOK, id, -32603, domain.Internal.Error())
		return
	}
	type content struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	writeRPCResult(w, id, struct {
		Content []content `json:"content"`
		IsError bool      `json:"isError"`
	}{[]content{{"text", string(body)}}, err != nil}, observe)
}
