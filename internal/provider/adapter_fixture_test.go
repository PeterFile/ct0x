package provider

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

const fixtureClaim = "synthetic-adapter-claim"
const fixtureMCPURL = "http://127.0.0.1:7310/api/v1/member-tools/mcp"
const fixtureVerifierMCPURL = "http://127.0.0.1:7310/api/v1/verifier-tools/mcp"
const fixtureSession = "acp-fixture-session"
const fixturePromptCacheKey = "server-session-key"

func genericFixture(t *testing.T, transport, mode string) (domain.Provider, domain.RunRequest) {
	t.Helper()
	dir := t.TempDir()
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "fixture-cli")
	if err := os.Symlink(program, path); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AW_ADAPTER_PARENT_ONLY", "synthetic-parent-value")
	env := []string{"HOME=" + dir, "TMPDIR=" + dir, "GORACE=atexit_sleep_ms=0", "AW_ADAPTER_FIXTURE=" + transport + "/" + mode}
	req := domain.RunRequest{ProviderID: "configured-fixture", SessionID: "platform-session", CWD: dir, Trust: domain.TrustedLocal,
		SystemPrompt: "trusted system instructions", Prompt: "fixture input", ClaimToken: fixtureClaim,
		MCPURL: fixtureMCPURL, MCPToken: fixtureClaim}
	return fixtureProvider(t, req.ProviderID, path, env, transport, mode), req
}

func fixtureProvider(t *testing.T, id, path string, env []string, transport, mode string) domain.Provider {
	t.Helper()
	d := AdapterDescriptor{ID: id, Path: path, Transport: AdapterTransport(transport), Env: env,
		Args: []string{"-test.run=^TestGenericAdapterFixtureProcess$"}, Timeout: 8 * time.Second}
	if mode == "mcp" || mode == "mcp-verifier" || mode == "mcp-unsupported" || mode == "case-mcp-http" {
		d.Capabilities.MCP = true
	}
	if mode == "timeout" {
		d.Timeout = 4 * time.Second
	}
	if strings.HasPrefix(mode, "tool-progress") || strings.HasPrefix(mode, "malformed-message-") ||
		mode == "trailing-missing-message-content" || mode == "telemetry" || mode == "prompt-cache-meta" {
		d.Version = "1.0.0"
	}
	base := struct{ domain.Provider }{New("", "", t.TempDir())}
	p, err := NewRegistry(base, d)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func startNonInteractiveFixture(t *testing.T, ctx context.Context, mode string) (*wire, string) {
	t.Helper()
	dir := t.TempDir()
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(program, "-test.run=^TestGenericAdapterFixtureProcess$")
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "TMPDIR=" + dir, "GORACE=atexit_sleep_ms=0", "AW_ADAPTER_FIXTURE=non-interactive/" + mode}
	w, err := startWire(ctx, cmd, func(domain.ProviderEvent) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	return w, dir
}

func awaitFixture(ctx context.Context, dir, name string) bool {
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}
	}
}

func TestGenericAdapterFixtureProcess(t *testing.T) {
	transport, mode, ok := strings.Cut(os.Getenv("AW_ADAPTER_FIXTURE"), "/")
	if !ok {
		return
	}
	fixtureCheck(os.Getenv("AW_ADAPTER_PARENT_ONLY") == "" && os.Getenv("HOME") != "" && os.Getenv("HOME") == os.Getenv("TMPDIR"))
	fixtureMark("started")
	if transport == "acp" {
		os.Exit(acpFixture(mode))
	}
	os.Exit(nonInteractiveFixture(mode))
}

func fixtureCheck(ok bool) {
	if !ok {
		os.Exit(91)
	}
}

func fixtureMark(name string) {
	fixtureCheck(os.WriteFile(name, nil, 0600) == nil)
}

func fixtureAwaitRelease() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	fixtureCheck(awaitFixture(ctx, ".", "release"))
}

func acpFixture(mode string) int {
	const version = "2.0"
	in, out := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	receive := func(method string, hasID bool, params any) json.RawMessage {
		var msg struct {
			JSONRPC string          `json:"jsonrpc"`
			Method  string          `json:"method"`
			ID      json.RawMessage `json:"id"`
			Params  json.RawMessage `json:"params"`
		}
		err := in.Decode(&msg)
		if err == io.EOF && ((method == "session/new" && (mode == "case-protocol-version" || mode == "case-mcp-http")) ||
			(method == "session/prompt" && mode == "case-session-id")) {
			return nil
		}
		fixtureCheck(err == nil && msg.JSONRPC == version && msg.Method == method && (msg.ID != nil) == hasID)
		if method == "session/prompt" {
			for _, value := range []string{`"promptCacheKey"`, `"prompt_cache_key"`, fixturePromptCacheKey} {
				fixtureCheck(!strings.Contains(string(msg.Params), value))
			}
		}
		fixtureCheck(json.Unmarshal(msg.Params, params) == nil)
		return msg.ID
	}
	reply := func(id json.RawMessage, result any) {
		fixtureCheck(out.Encode(map[string]any{"jsonrpc": version, "id": id, "result": result}) == nil)
	}
	notify := func(sessionField, session string, update map[string]any) {
		fixtureCheck(out.Encode(map[string]any{"jsonrpc": version, "method": "session/update", "params": map[string]any{
			sessionField: session, "update": update,
		}}) == nil)
	}
	update := func(session, kind, text string) {
		sessionField, kindField, textField := "sessionId", "sessionUpdate", "text"
		if session == fixtureSession && kind == "agent_message_chunk" {
			switch mode {
			case "case-update-session":
				sessionField = "SESSIONID"
			case "case-update-kind":
				kindField = "SESSIONUPDATE"
			case "case-update-text":
				textField = "TEXT"
			}
		}
		notify(sessionField, session, map[string]any{kindField: kind, "content": map[string]string{"type": "text", textField: text}})
	}
	toolCall := func(status string, content []any) {
		payload := map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": "fixture-progress", "name": "read_file", "title": "Read /private/host/secret",
			"locations": []map[string]string{{"path": filepath.Join(os.Getenv("HOME"), "docs/fixture.md")}},
			"kind":      "read", "status": status,
		}
		if content != nil {
			payload["content"] = content
		}
		notify("sessionId", fixtureSession, payload)
	}
	toolCallUpdate := func(status string) {
		notify("sessionId", fixtureSession, map[string]any{
			"sessionUpdate": "tool_call_update", "toolCallId": "fixture-progress", "status": status,
			"content": json.RawMessage(`[{"type":"content","content":{"type":"text","text":"fixture tool output"}}]`),
		})
	}
	permission := func(wantOutcome, wantOption string) {
		fixtureCheck(out.Encode(map[string]any{"jsonrpc": version, "id": "permission-1", "method": "session/request_permission", "params": map[string]any{
			"sessionId": fixtureSession,
			"toolCall":  map[string]string{"toolCallId": "fixture-tool"},
			"options":   []map[string]string{{"kind": "allow_once", "optionId": "allow", "name": "Allow"}, {"kind": "reject_once", "optionId": "deny", "name": "Reject"}},
		}}) == nil)
		var response struct {
			JSONRPC string `json:"jsonrpc"`
			ID      string `json:"id"`
			Result  struct {
				Outcome struct{ Outcome, OptionID string }
			}
		}
		fixtureCheck(in.Decode(&response) == nil && response.JSONRPC == version && response.ID == "permission-1")
		fixtureCheck(response.Result.Outcome.Outcome == wantOutcome && response.Result.Outcome.OptionID == wantOption)
	}
	var init struct {
		ProtocolVersion    int            `json:"protocolVersion"`
		ClientCapabilities map[string]any `json:"clientCapabilities"`
	}
	id := receive("initialize", true, &init)
	fixtureCheck(init.ProtocolVersion == 1 && init.ClientCapabilities != nil && len(init.ClientCapabilities) == 0)
	agentVersion := 1
	if mode == "version" {
		agentVersion = 2
	}
	protocolField, httpField := "protocolVersion", "http"
	if mode == "case-protocol-version" {
		protocolField = "PROTOCOLVERSION"
	}
	if mode == "case-mcp-http" {
		httpField = "HTTP"
	}
	reply(id, map[string]any{protocolField: agentVersion, "agentCapabilities": map[string]any{
		"mcpCapabilities": map[string]bool{httpField: mode != "mcp-unsupported"},
	}})
	if mode == "version" || mode == "mcp-unsupported" {
		fixtureCheck(in.Decode(new(any)) == io.EOF)
		return 0
	}
	var setup struct {
		CWD        string `json:"cwd"`
		MCPServers []struct {
			Type, Name, URL string
			Headers         []struct{ Name, Value string }
		} `json:"mcpServers"`
	}
	id = receive("session/new", true, &setup)
	if id == nil {
		return 0
	}
	requestedDir, requestedErr := os.Stat(setup.CWD)
	workingDir, workingErr := os.Stat(".")
	fixtureCheck(filepath.IsAbs(setup.CWD) && requestedErr == nil && workingErr == nil &&
		os.SameFile(requestedDir, workingDir) && setup.MCPServers != nil)
	if mode == "mcp" || mode == "mcp-verifier" || mode == "case-mcp-http" {
		name, endpoint := "aw_member", fixtureMCPURL
		if mode == "mcp-verifier" {
			name, endpoint = "aw_verifier", fixtureVerifierMCPURL
		}
		fixtureCheck(len(setup.MCPServers) == 1)
		mcp := setup.MCPServers[0]
		fixtureCheck(mcp.Type == "http" && mcp.Name == name && mcp.URL == endpoint && len(mcp.Headers) == 1)
		fixtureCheck(mcp.Headers[0].Name == "Authorization" && mcp.Headers[0].Value == "Bearer "+fixtureClaim)
	} else {
		fixtureCheck(len(setup.MCPServers) == 0)
	}
	if mode == "auth-required" || mode == "case-error-code" {
		codeField := "code"
		if mode == "case-error-code" {
			codeField = "CODE"
		}
		fixtureCheck(out.Encode(map[string]any{"jsonrpc": version, "id": id, "error": map[string]any{codeField: -32000, "message": "fixture ignored"}}) == nil)
		fixtureCheck(in.Decode(new(any)) == io.EOF)
		return 0
	}
	sessionField := "sessionId"
	if mode == "case-session-id" {
		sessionField = "SESSIONID"
	}
	session := map[string]any{sessionField: fixtureSession}
	modelConfig := func(model string) []map[string]any {
		return []map[string]any{{
			"id": "active-model", "type": "select", "category": "model", "currentValue": model,
			"options": []map[string]string{{"value": model}},
		}}
	}
	if strings.HasPrefix(mode, "context-") && mode != "context-no-model" {
		model := "fixture-model"
		if mode == "context-claim-model" {
			model = fixtureClaim
		}
		session["configOptions"] = modelConfig(model)
	}
	reply(id, session)
	var prompt struct {
		SessionID string                        `json:"sessionId"`
		Prompt    []struct{ Type, Text string } `json:"prompt"`
	}
	id = receive("session/prompt", true, &prompt)
	if id == nil {
		return 0
	}
	fixtureCheck(prompt.SessionID == fixtureSession && len(prompt.Prompt) == 2)
	fixtureCheck(prompt.Prompt[0].Type == "text" && prompt.Prompt[0].Text == "trusted system instructions")
	fixtureCheck(prompt.Prompt[1].Type == "text" && prompt.Prompt[1].Text == "fixture input")
	fixtureMark("input-received")
	update("foreign-session", "agent_message_chunk", "foreign text")
	update(fixtureSession, "agent_thought_chunk", "private thought")
	switch mode {
	case "tool-progress", "tool-progress-only", "tool-progress-invalid-terminal":
		toolCall("pending", []any{})
		toolCallUpdate("in_progress")
		toolCallUpdate("completed")
	case "cancelled":
		toolCall("pending", nil)
	case "trailing-update":
		toolCall("completed", nil)
	}
	if mode == "tool-progress" {
		notify("sessionId", "foreign-session", map[string]any{"sessionUpdate": "agent_message_chunk", "content": []any{}})
		notify("sessionId", fixtureSession, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{
			"type": "resource_link", "uri": "file:///fixture/example.txt", "name": "Fixture example",
		}})
	}
	switch mode {
	case "case-stop-reason-without-text", "tool-progress-only", "tool-progress-invalid-terminal":
	case "malformed-message-content":
		notify("sessionId", fixtureSession, map[string]any{"sessionUpdate": "agent_message_chunk", "content": []any{}})
	case "malformed-message-text":
		notify("sessionId", fixtureSession, map[string]any{
			"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": nil},
		})
	case "malformed-message-missing-content", "malformed-message-null-content", "malformed-message-missing-type":
		update(fixtureSession, "agent_message_chunk", "hello ")
		message := map[string]any{"sessionUpdate": "agent_message_chunk"}
		switch mode {
		case "malformed-message-null-content":
			message["content"] = nil
		case "malformed-message-missing-type":
			message["content"] = map[string]string{"text": "world"}
		}
		notify("sessionId", fixtureSession, message)
	default:
		update(fixtureSession, "agent_message_chunk", "hello ")
		update(fixtureSession, "agent_message_chunk", "world")
	}
	usageUpdate := func(session string, used, size any, metadata ...map[string]any) {
		payload := map[string]any{"sessionUpdate": "usage_update", "used": used, "size": size}
		if len(metadata) != 0 {
			payload["_meta"] = metadata[0]
		}
		notify("sessionId", session, payload)
	}
	child := map[string]any{"opencode/child-session": map[string]any{"id": "child", "parentID": fixtureSession}}
	switch mode {
	case "context-end-turn-usage", "context-current", "context-no-model", "context-claim-model", "context-no-generation", "context-unclean-exit", "context-refusal":
		usageUpdate(fixtureSession, 9_000, 16_000)
		usageUpdate(fixtureSession, 12_001, 16_000)
		usageUpdate("foreign-session", 1, 16_000)
		usageUpdate(fixtureSession, 1, 16_000, child)
	case "context-foreign":
		usageUpdate("foreign-session", 12_001, 16_000)
		usageUpdate(fixtureSession, 12_001, 16_000, child)
		fixtureCheck(out.Encode(map[string]any{"jsonrpc": version, "method": "session/update", "params": map[string]any{
			"sessionId": fixtureSession, "_meta": child, "update": map[string]any{
				"sessionUpdate": "usage_update", "used": 12_001, "size": 16_000,
			},
		}}) == nil)
	case "context-model-switched":
		usageUpdate(fixtureSession, 12_001, 16_000)
		notify("sessionId", fixtureSession, map[string]any{
			"sessionUpdate": "config_option_update", "configOptions": modelConfig("alternate-model"),
		})
	case "context-malformed-after":
		usageUpdate(fixtureSession, 12_001, 16_000)
		fallthrough
	case "context-malformed":
		usageUpdate(fixtureSession, "12001", 16_000)
		usageUpdate(fixtureSession, -1, 16_000)
		usageUpdate(fixtureSession, 12_001, 0)
		usageUpdate(fixtureSession, 12_001, nil)
	}
	if mode == "crash" {
		return 7
	}
	if mode == "timeout" {
		fixtureCheck(in.Decode(new(any)) == io.EOF)
		return 0
	}
	if mode == "permission-denied" {
		permission("selected", "deny")
	}
	stop := "end_turn"
	switch mode {
	case "duplicate-stop-reason", "duplicate-stop-reason-alias", "duplicate-result":
		result := `"result":{"stopReason":"refusal","stopReason":"end_turn"}`
		switch mode {
		case "duplicate-stop-reason-alias":
			result = `"result":{"stopReason":"refusal","STOPREASO\u004e":"end_turn"}`
		case "duplicate-result":
			result = `"result":{"stopReason":"refusal"},"result":{"stopReason":"end_turn"}`
		}
		_, err := io.WriteString(os.Stdout, `{"jsonrpc":"2.0","id":`+string(id)+`,`+result+"}\n")
		fixtureCheck(err == nil)
		fixtureCheck(in.Decode(new(any)) == io.EOF)
		fixtureMark("prompt-result-written")
		return 0
	case "wrong-id":
		id = json.RawMessage(`999`)
	case "invalid-stop", "max_tokens", "max_turn_requests", "refusal":
		stop = mode
	case "context-refusal":
		stop = "refusal"
	case "unsolicited-cancelled":
		stop = "cancelled"
	case "cancelled", "cancel-lost", "cancel-conflict", "cancel-case-envelope", "cancel-case-stop-reason":
		var cancellation struct {
			SessionID string `json:"sessionId"`
		}
		receive("session/cancel", false, &cancellation)
		fixtureCheck(cancellation.SessionID == fixtureSession)
		permission("cancelled", "")
		fixtureMark("cancel-received")
		fixtureAwaitRelease()
		if mode == "cancel-lost" {
			return 0
		}
		if mode == "cancelled" {
			toolCallUpdate("failed")
		}
		update(fixtureSession, "agent_message_chunk", " after cancel")
		stop = "cancelled"
	}
	rpcField, stopField := "jsonrpc", "stopReason"
	switch mode {
	case "case-envelope", "cancel-case-envelope":
		rpcField = "JSONRPC"
	case "case-stop-reason", "case-stop-reason-without-text", "cancel-case-stop-reason", "tool-progress-invalid-terminal":
		stopField = "STOPREASON"
	}
	result := map[string]any{stopField: stop}
	switch mode {
	case "context-end-turn-usage":
		notify("sessionId", fixtureSession, map[string]any{
			"sessionUpdate": "usage_update", "used": 80, "size": 16000,
			"cost": map[string]any{"amount": 3.25, "currency": "USD"},
		})
		result["usage"] = map[string]int{"totalTokens": 120, "inputTokens": 99, "outputTokens": 6,
			"thoughtTokens": 9, "cachedReadTokens": 4, "cachedWriteTokens": 2}
	case "end-turn-usage", "end-turn-invalid-sum", "end-turn-child-usage", "end-turn-overflow":
		u := map[string]int64{"inputTokens": 99, "outputTokens": 6, "thoughtTokens": 9, "cachedReadTokens": 6, "totalTokens": 120}
		switch mode {
		case "end-turn-invalid-sum":
			u["totalTokens"] = 115
		case "end-turn-child-usage":
			result["_meta"] = map[string]string{"opencode/child-session": "other"}
		case "end-turn-overflow":
			u["outputTokens"] = 1<<63 - 1
		}
		result["usage"] = u
	}
	frame := map[string]any{rpcField: version, "id": id, "result": result}
	if mode == "extensions" {
		frame["fixtureExtension"] = []string{"protocol extension"}
		result["_meta"] = map[string]string{"STOPREASON": "unrelated extension data"}
	} else if mode == "prompt-cache-meta" {
		result["_meta"] = map[string]any{"promptCacheKeyApplied": true, "vendorNote": "ok"}
	}
	fixtureCheck(out.Encode(frame) == nil)
	fixtureCheck(in.Decode(new(any)) == io.EOF)
	fixtureMark("prompt-result-written")
	if mode == "context-trailing" {
		usageUpdate(fixtureSession, 12_001, 16_000)
	}
	if mode == "context-unclean-exit" {
		return 6
	}
	if strings.HasPrefix(mode, "trailing-") || mode == "cancel-conflict" {
		for range 24 {
			update("foreign-session", "agent_message_chunk", "foreign tail")
		}
		switch mode {
		case "trailing-update":
			toolCallUpdate("completed")
			update(fixtureSession, "agent_message_chunk", " after stop")
		case "trailing-missing-message-content":
			notify("sessionId", fixtureSession, map[string]any{"sessionUpdate": "agent_message_chunk"})
		case "trailing-conflict":
			reply(id, map[string]string{"stopReason": "refusal"})
		case "trailing-error":
			fixtureCheck(out.Encode(map[string]any{"jsonrpc": version, "id": id, "error": map[string]any{"code": -32000, "message": "fixture error"}}) == nil)
		case "trailing-malformed":
			_, err := io.WriteString(os.Stdout, "{\n")
			fixtureCheck(err == nil)
		case "trailing-oversize":
			_, err := io.WriteString(os.Stdout, strings.Repeat("x", maxWireFrame))
			fixtureCheck(err == nil)
		case "cancel-conflict":
			reply(id, map[string]string{"stopReason": "end_turn"})
		}
		fixtureMark("trailing-frames-written")
	}
	if mode == "unclean-exit" {
		return 7
	}
	return 0
}

func nonInteractiveFixture(mode string) int {
	const success = `{"version":1,"status":"succeeded","text":"reply"}` + "\n"
	const cancelled = `{"version":1,"status":"cancelled"}` + "\n"
	in := json.NewDecoder(os.Stdin)
	in.DisallowUnknownFields()
	switch mode {
	case "cancel-before-input", "success-before-input":
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, syscall.SIGTERM)
		defer signal.Stop(stop)
		fixtureMark("cancel-ready")
		input, err := io.ReadAll(os.Stdin)
		fixtureCheck(err == nil && len(input) == 0)
		<-stop
		output, exit := cancelled, 2
		if mode == "success-before-input" {
			output, exit = success, 0
		}
		_, err = io.WriteString(os.Stdout, output)
		fixtureCheck(err == nil)
		return exit
	case "cancel-partial-input":
		var first [1]byte
		_, err := io.ReadFull(os.Stdin, first[:])
		fixtureCheck(err == nil && first[0] == '{')
		fixtureMark("partial-input-received")
		fixtureAwaitRelease()
		_, _ = io.WriteString(os.Stdout, `{"version":1,"status":"failed"}`+"\n")
		return 1
	}
	var input struct {
		Version        int     `json:"version"`
		SystemPrompt   string  `json:"system_prompt"`
		Prompt         *string `json:"prompt"`
		Model          string  `json:"model"`
		ThinkingLevel  string  `json:"thinking_level"`
		PromptCacheKey string  `json:"prompt_cache_key"`
	}
	fixtureCheck(in.Decode(&input) == nil && in.Decode(new(any)) == io.EOF)
	wantPrompt := "fixture input"
	if mode == "empty-prompt" {
		wantPrompt = ""
	}
	fixtureCheck(input.Version == 1 && input.SystemPrompt == "trusted system instructions" && input.Prompt != nil && *input.Prompt == wantPrompt)
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM)
	defer signal.Stop(stop)
	fixtureMark("input-received")
	var output string
	exit := 0
	switch mode {
	case "success", "empty-prompt":
		output = success
	case "progress":
		fixtureAwaitRelease()
		output = success
	case "failure":
		output, exit = `{"version":1,"status":"failed"}`+"\n", 1
	case "escaped-status":
		output = `{"version":1,"statu\u0073":"succeeded","text":"reply"}` + "\n"
	case "null-text":
		output = `{"version":1,"status":"succeeded","text":null}` + "\n"
	case "bad-json":
		output = "human readable output\n"
	case "wrong-version":
		output = `{"version":2,"status":"succeeded","text":"reply"}` + "\n"
	case "uppercase-status":
		output = `{"version":1,"STATUS":"succeeded"}` + "\n"
	case "mixed-case-version":
		output, exit = `{"Version":1,"status":"failed"}`+"\n", 1
	case "uppercase-text":
		output = `{"version":1,"status":"succeeded","TEXT":"reply"}` + "\n"
	case "missing-version":
		output = `{"status":"succeeded"}` + "\n"
	case "missing-status":
		output = `{"version":1}` + "\n"
	case "null-version":
		output = `{"version":null,"status":"succeeded"}` + "\n"
	case "null-status":
		output = `{"version":1,"status":null}` + "\n"
	case "string-version":
		output = `{"version":"1","status":"succeeded"}` + "\n"
	case "numeric-text":
		output = `{"version":1,"status":"succeeded","text":1}` + "\n"
	case "duplicate":
		output = success + success
	case "duplicate-same-line":
		output = strings.TrimSpace(success) + " " + success
	case "duplicate-status":
		output = `{"version":1,"status":"failed","status":"succeeded","text":"reply"}` + "\n"
	case "duplicate-status-alias":
		output = `{"version":1,"status":"failed","Statu\u0073":"succeeded","text":"reply"}` + "\n"
	case "duplicate-escaped-status":
		output = `{"version":1,"status":"failed","statu\u0073":"succeeded"}` + "\n"
	case "duplicate-version":
		output = `{"version":null,"version":1,"status":"succeeded","text":"reply"}` + "\n"
	case "duplicate-text":
		output = `{"version":1,"status":"succeeded","text":"ignored","text":"reply"}` + "\n"
	case "oversize-tail":
		output = success + strings.Repeat("x", 17<<20)
	case "telemetry":
		output = `{"version":1,"status":"succeeded","text":"reply","model":"ni-model","usage":{"input_tokens":12,"cache_read_tokens":4,"output_tokens":7},"context_window":{"window_tokens":64000,"latest_tokens":16,"basis":"sampled"},"prompt_cache_key_applied":true}` + "\n"
	case "telemetry-bad-usage":
		output = `{"version":1,"status":"succeeded","text":"reply","usage":{"input_tokens":-1}}` + "\n"
	case "artifact-field":
		output = `{"version":1,"status":"succeeded","artifact":"accepted"}` + "\n"
	case "exit-conflict":
		output, exit = success, 1
	case "crash":
		exit = 7
	case "timeout":
		time.Sleep(30 * time.Second)
	case "cancel-after-receipt":
		_, err := io.WriteString(os.Stdout, cancelled)
		fixtureCheck(err == nil)
		<-stop
		fixtureMark("cancel-received")
		return 2
	case "cancelled", "cancel-lost", "cancel-uppercase-status":
		<-stop
		fixtureMark("cancel-received")
		fixtureAwaitRelease()
		switch mode {
		case "cancelled":
			output, exit = cancelled, 2
		case "cancel-uppercase-status":
			output, exit = `{"version":1,"STATUS":"cancelled"}`+"\n", 2
		}
	}
	_, _ = io.WriteString(os.Stderr, "ignored synthetic diagnostic\n")
	_, _ = io.WriteString(os.Stdout, output)
	return exit
}
