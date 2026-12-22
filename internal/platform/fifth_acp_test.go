package platform_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestSeabirdACPProcess(t *testing.T) {
	if os.Getenv("AW_SEABIRD_FIXTURE") != "1" {
		return
	}
	home := os.Getenv("SEABIRD_HOME")
	store := os.Getenv("AW_SESSION_DIR")
	ticket, err := os.ReadFile(filepath.Join(home, "ticket"))
	if err != nil || string(ticket) != "seabird-fixture" || !filepath.IsAbs(store) || store == home {
		os.Exit(10)
	}
	log, err := os.OpenFile(filepath.Join(home, "events"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		os.Exit(11)
	}
	check := func(ok bool, step string) {
		if !ok {
			fmt.Fprintln(log, "failed", step)
			os.Exit(12)
		}
	}
	decoder, encoder := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	type request struct {
		Method string
		ID     int
		Params struct {
			SessionID, ConfigID, Value string
			Prompt                     []struct{ Text string }
			MCPServers                 []struct {
				Name, URL string
				Headers   []struct{ Name, Value string }
			}
		}
	}
	read := func() request {
		var req request
		check(decoder.Decode(&req) == nil, "request")
		return req
	}
	reply := func(req request, result any) {
		check(encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}) == nil, "reply")
	}
	begin := read()
	check(begin.Method == "initialize", "initialize")
	reply(begin, map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{
		"sessionCapabilities": map[string]any{"resume": struct{}{}},
		"mcpCapabilities":     map[string]bool{"http": true},
	}})
	const session = "seabird-session"
	statePath := filepath.Join(store, session)
	prior, err := os.ReadFile(statePath)
	setup := read()
	if os.IsNotExist(err) {
		check(setup.Method == "session/new" && setup.Params.SessionID == "", "new")
	} else {
		check(err == nil && setup.Method == "session/resume" && setup.Params.SessionID == session, "resume")
	}
	fmt.Fprintln(log, setup.Method)
	models := func(current string) map[string]any {
		return map[string]any{"sessionId": session, "configOptions": []map[string]any{{
			"id": "model", "category": "model", "type": "select", "currentValue": current,
			"options": []map[string]string{{"value": "lab/fast"}, {"value": "lab/reason"}},
		}}}
	}
	reply(setup, models("lab/fast"))
	command := read()
	check(command.Params.SessionID == session, "session")
	if command.Method == "_seabird/compact" {
		check(string(prior) == "延续第一轮" && len(setup.Params.MCPServers) == 0, "compact")
		check(os.WriteFile(statePath, []byte("compacted"), 0600) == nil, "save-compaction")
		fmt.Fprintln(log, command.Method)
		reply(command, map[string]string{"sessionId": session, "status": "completed"})
		os.Exit(0)
	}
	check(command.Method == "session/set_config_option" && command.Params.ConfigID == "model" && command.Params.Value == "lab/reason", "model")
	fmt.Fprintln(log, command.Params.Value)
	reply(command, models(command.Params.Value))
	prompt := read()
	check(prompt.Method == "session/prompt" && prompt.Params.SessionID == session, "prompt")
	check(len(setup.Params.MCPServers) == 1, "member-mcp")
	mcp := setup.Params.MCPServers[0]
	check(mcp.Name == domain.MemberMCPName && len(mcp.Headers) == 1 && mcp.Headers[0].Name == "Authorization", "tool-route")
	check(callGenericFixtureMCP("tool-call", mcp.URL, mcp.Headers[0].Value, nil), "list_members")
	fmt.Fprintln(log, "list_members")
	step := map[string]struct{ marker, reply string }{
		"":          {"seabird-request-101", "第一轮"},
		"第一轮":       {"seabird-request-202", "延续第一轮"},
		"compacted": {"seabird-request-303", "等待取消"},
	}[string(prior)]
	parts := prompt.Params.Prompt
	check(step.marker != "" && len(parts) != 0 && strings.Contains(parts[len(parts)-1].Text, step.marker), "prompt-content")
	text := step.reply
	check(encoder.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
		"sessionId": session, "update": map[string]any{
			"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": text},
		},
	}}) == nil, "update")
	reason := "end_turn"
	if string(prior) == "compacted" {
		stop := read()
		check(stop.Method == "session/cancel" && stop.Params.SessionID == session, "cancel")
		fmt.Fprintln(log, stop.Method)
		reason = "cancelled"
	} else {
		check(os.WriteFile(statePath, []byte(text), 0600) == nil, "save")
	}
	reply(prompt, map[string]string{"stopReason": reason})
	os.Exit(0)
}
