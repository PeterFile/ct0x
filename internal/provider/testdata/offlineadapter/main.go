package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"time"
)

type offlineFixturePrompt struct {
	ProtectedFile string `json:"protected_file"`
	Address       string `json:"address"`
}

func main() {
	os.Exit(runFixture())
}

func runFixture() int {
	scanner := bufio.NewScanner(os.Stdin)
	if !scanner.Scan() {
		return 88
	}
	var header struct {
		Method string
		ID     int
		Prompt string
	}
	if json.Unmarshal(scanner.Bytes(), &header) != nil {
		return 89
	}
	out := json.NewEncoder(os.Stdout)
	reply := func(id int, result any) bool {
		return out.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result}) == nil
	}
	if header.Method == "" {
		text, err := exerciseOfflineFixture(header.Prompt)
		if err != nil {
			_ = out.Encode(map[string]any{"version": 1, "status": "failed", "text": err.Error()})
			return 1
		}
		_ = out.Encode(map[string]any{"version": 1, "status": "succeeded", "text": text})
		return 0
	}
	init := map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]bool{"loadSession": true}}
	if header.Method != "initialize" || !reply(header.ID, init) || !scanner.Scan() {
		return 90
	}
	var session struct {
		Method string
		ID     int
		Params struct {
			CWD        string
			SessionID  string `json:"sessionId"`
			MCPServers []json.RawMessage
		}
	}
	if json.Unmarshal(scanner.Bytes(), &session) != nil || len(session.Params.MCPServers) != 0 {
		return 91
	}
	if cwd, err := os.Getwd(); err != nil || cwd != session.Params.CWD {
		return 92
	}
	loaded := session.Method == "session/load" && session.Params.SessionID == "local-fixture"
	if loaded {
		_ = out.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
			"sessionId": "local-fixture", "update": map[string]any{
				"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": "history"},
			},
		}})
		if !reply(session.ID, struct{}{}) {
			return 93
		}
	} else if session.Method != "session/new" || session.Params.SessionID != "" || !reply(session.ID, map[string]string{"sessionId": "local-fixture"}) {
		return 93
	}
	if !scanner.Scan() {
		return 93
	}
	var prompt struct {
		Method string
		ID     int
		Params struct {
			SessionID string `json:"sessionId"`
			Prompt    []struct{ Text string }
		}
	}
	if json.Unmarshal(scanner.Bytes(), &prompt) != nil || prompt.Params.SessionID != "local-fixture" {
		return 94
	}
	if loaded && prompt.Method == "_workspace/compact" && len(prompt.Params.Prompt) == 0 {
		_ = reply(prompt.ID, map[string]string{"sessionId": prompt.Params.SessionID, "status": "completed"})
		return 0
	}
	if prompt.Method != "session/prompt" || len(prompt.Params.Prompt) == 0 || len(prompt.Params.Prompt) > 2 {
		return 94
	}
	text, err := exerciseOfflineFixture(prompt.Params.Prompt[len(prompt.Params.Prompt)-1].Text)
	if loaded {
		text = "continued " + text
	}
	stop := "end_turn"
	if err != nil {
		text, stop = err.Error(), "refusal"
	}
	_ = out.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
		"sessionId": "local-fixture", "update": map[string]any{
			"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": text},
		},
	}})
	_ = reply(prompt.ID, map[string]string{"stopReason": stop})
	return 0
}

func exerciseOfflineFixture(input string) (string, error) {
	if os.Getenv("AW_ADAPTER_HOST_ONLY") != "" || os.Getenv("AW_PROVIDER_ADAPTERS") != "" {
		return "", errors.New("fixture received the parent environment")
	}
	if cwd, err := os.Getwd(); err != nil || cwd != os.Getenv("HOME") {
		return "", fmt.Errorf("fixture did not start in the private directory: %v", err)
	}
	if strings.Contains(input, "请确认离线协作探针") {
		return "离线适配器已回复", nil
	}
	var prompt offlineFixturePrompt
	if err := json.Unmarshal([]byte(input), &prompt); err != nil {
		return "", err
	}
	if _, err := os.ReadFile(prompt.ProtectedFile); !errors.Is(err, os.ErrPermission) {
		return "", fmt.Errorf("external read was not rejected by the kernel: %v", err)
	}
	if err := os.WriteFile(prompt.ProtectedFile, []byte("unexpected"), 0600); !errors.Is(err, os.ErrPermission) {
		return "", fmt.Errorf("external write was not rejected by the kernel: %v", err)
	}
	if err := os.Chmod(prompt.ProtectedFile, 0644); !errors.Is(err, os.ErrPermission) {
		return "", fmt.Errorf("external mode change was not rejected by the kernel: %v", err)
	}
	if err := os.WriteFile("private-output", []byte("ok"), 0600); err != nil {
		return "", err
	}
	if conn, err := net.DialTimeout("tcp", prompt.Address, 2*time.Second); err == nil {
		conn.Close()
		return "", errors.New("fixture connected outside the sandbox")
	} else if !errors.Is(err, os.ErrPermission) {
		return "", fmt.Errorf("network was not rejected by the kernel: %v", err)
	}
	if err := exec.Command("/bin/true").Run(); !errors.Is(err, os.ErrPermission) {
		return "", fmt.Errorf("child process was not rejected by the kernel: %v", err)
	}
	return "kernel proof", nil
}
