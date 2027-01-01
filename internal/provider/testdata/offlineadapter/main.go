package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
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
	if len(os.Args) == 2 && os.Args[1] == "session" {
		return runAccountSession()
	}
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
		if header.Prompt == "接力收到会话" {
			_ = out.Encode(map[string]any{"version": 1, "status": "succeeded", "text": "unexpected", "native_session_id": "new-session"})
			return 0
		}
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
	if input == "接力首步" {
		return "已就地写入", os.WriteFile("result.md", []byte("首步资料"), 0600)
	}
	if input == "核对接力输入" {
		data, err := os.ReadFile("input.md")
		if err != nil {
			return "", err
		}
		if err := os.WriteFile("result.md", append([]byte("整理："), data...), 0600); err != nil {
			return "", err
		}
		if os.Chmod("input.md", 0600) == nil {
			return "可以修改输入权限", nil
		}
		if os.WriteFile("input.md", []byte("已改写"), 0600) == nil {
			return "可以覆盖输入", nil
		}
		if os.Link("input.md", "input-link.md") == nil {
			return "可以链接输入", nil
		}
		if os.Rename("result.md", "input.md") == nil {
			return "可以替换输入", nil
		}
		if os.Rename("input.md", "changed.md") == nil {
			return "可以更名输入", nil
		}
		if os.Remove("input.md") == nil {
			return "可以删除输入", nil
		}
		return "已读取且无法改写输入", nil
	}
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

func runAccountSession() int {
	var in struct {
		Prompt          string
		Model           string
		ThinkingLevel   string `json:"thinking_level"`
		NativeSessionID string `json:"native_session_id"`
		Operation       string
	}
	if json.NewDecoder(os.Stdin).Decode(&in) != nil || os.Getenv("AW_ADAPTER_HOST_ONLY") != "" || os.Getenv("AW_TEST_OPTION") != "with space=ok" {
		return 70
	}
	home := os.Getenv("AW_ACCOUNT_DIR")
	stateDir := os.Getenv("HOME")
	if home == "" {
		home = stateDir
		stateDir = os.Getenv("AW_SESSION_DIR")
		if !filepath.IsAbs(stateDir) || stateDir == home {
			return 79
		}
	}
	account, err := os.ReadFile(filepath.Join(home, "ticket"))
	if err != nil || string(account) != filepath.Base(home) || in.Model != "local/standard" || in.ThinkingLevel != "balanced" {
		return 71
	}
	saved := filepath.Join(stateDir, "saved")
	reply := map[string]any{"version": 1, "native_session_id": "saved", "status": "succeeded"}
	if in.Prompt == "create" && in.NativeSessionID == "" {
		file, err := os.OpenFile(saved, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return 72
		}
		if _, err = file.Write(account); err != nil || file.Close() != nil {
			return 73
		}
		reply["text"] = string(account) + "-created"
	} else if in.NativeSessionID == "saved" {
		state, err := os.ReadFile(saved)
		if err != nil || !strings.HasPrefix(string(state), string(account)) {
			return 74
		}
		if in.Operation == "compact" && in.Prompt == "" {
			if os.WriteFile(saved, append(state, "-compacted"...), 0600) != nil {
				return 75
			}
			reply["status"] = "compacted"
		} else if in.Prompt == "resume" {
			reply["text"] = string(state)
		} else {
			return 76
		}
	} else {
		return 77
	}
	if json.NewEncoder(os.Stdout).Encode(reply) != nil {
		return 78
	}
	return 0
}
