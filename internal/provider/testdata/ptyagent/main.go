package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

type input struct {
	ThinkingLevel   string `json:"thinking_level"`
	Version         int    `json:"version"`
	RequestID       string `json:"request_id"`
	Prompt          string `json:"prompt"`
	SystemPrompt    string `json:"system_prompt"`
	Model           string `json:"model"`
	PromptCacheKey  string `json:"prompt_cache_key"`
	NativeSessionID string `json:"native_session_id"`
	Operation       string `json:"operation"`
	MCP             *struct {
		URL   string `json:"url"`
		Token string `json:"token"`
	} `json:"mcp"`
}

type frame struct {
	Version               int             `json:"version"`
	Type                  string          `json:"type"`
	NativeSessionID       string          `json:"native_session_id,omitempty"`
	RequestID             string          `json:"request_id,omitempty"`
	Text                  string          `json:"text,omitempty"`
	Status                string          `json:"status,omitempty"`
	Model                 string          `json:"model,omitempty"`
	Usage                 json.RawMessage `json:"usage,omitempty"`
	ContextWindow         json.RawMessage `json:"context_window,omitempty"`
	PromptCacheKeyApplied *bool           `json:"prompt_cache_key_applied,omitempty"`
}

func main() {
	os.Exit(run())
}

func run() int {
	if _, err := unix.IoctlGetWinsize(0, unix.TIOCGWINSZ); err != nil {
		return 90
	}
	mode, err := unix.IoctlGetTermios(0, termiosRead)
	if err != nil {
		return 91
	}
	mode.Iflag &^= unix.ICRNL | unix.IXON
	mode.Oflag &^= unix.OPOST
	mode.Lflag &^= unix.ICANON | unix.ECHO
	mode.Cc[unix.VMIN], mode.Cc[unix.VTIME] = 1, 0
	if unix.IoctlSetTermios(0, termiosWrite, mode) != nil {
		return 92
	}
	encoder := json.NewEncoder(os.Stdout)
	var request input
	send := func(kind, text, status string) {
		if err := encoder.Encode(frame{Version: 1, Type: kind, RequestID: request.RequestID, Text: text, Status: status}); err != nil {
			os.Exit(93)
		}
	}
	if len(os.Args) == 2 && os.Args[1] == "stop-before-ready" {
		return 88
	}
	send("ready", "", "")
	reader := bufio.NewReader(os.Stdin)
	line, err := reader.ReadBytes('\n')
	if err != nil {
		return 94
	}
	if json.Unmarshal(line, &request) != nil || request.Version != 1 || request.RequestID == "" {
		return 95
	}
	if strings.Contains(string(line), "synthetic-pty-control-claim") {
		return 99
	}
	if request.Model == "account" || request.Model == "mcp" {
		home := os.Getenv("AW_TEST_PTY_HOME")
		if !filepath.IsAbs(home) || filepath.Base(home) != "synthetic-pty-account" || strings.Contains(string(line), home) {
			return 71
		}
		if login, err := os.ReadFile(filepath.Join(home, "synthetic-login")); err != nil || string(login) != "fixture-only" {
			return 72
		}
	}
	switch request.Model {
	case "account":
		send("delta", "account", "")
		send("done", "", "succeeded")
		return 0
	case "session", "wrong-session", "missing-session", "no-receipt", "chat-receipt", "compact-delta":
		status, session := "succeeded", "saved-pty"
		switch {
		case request.Operation == "compact" && request.Prompt == "" && request.SystemPrompt == "" && request.NativeSessionID == session:
			status = "compacted"
		case request.Operation == "" && request.NativeSessionID == "" && request.Prompt == "fresh":
			send("delta", "new", "")
		case request.Operation == "" && request.NativeSessionID == session && request.Prompt == "again":
			send("delta", "continued", "")
		default:
			return 81
		}
		switch request.Model {
		case "wrong-session":
			session = "other-pty"
		case "missing-session":
			session = ""
		case "no-receipt":
			return 0
		case "chat-receipt":
			status = "succeeded"
		case "compact-delta":
			send("delta", "unexpected", "")
		}
		if err := encoder.Encode(frame{
			Version: 1, Type: "done", RequestID: request.RequestID, Status: status, NativeSessionID: session,
			Model: "pty-model", ContextWindow: json.RawMessage(`{"window_tokens":32000,"latest_tokens":27}`),
		}); err != nil {
			return 93
		}
		return 0
	case "mcp":
		if request.ThinkingLevel == "proxied" && !strings.HasPrefix(os.Getenv("HTTPS_PROXY"), "http://127.0.0.1:") {
			return 73
		}
		if request.MCP == nil || request.MCP.Token == "" {
			return 82
		}
		if data, err := os.ReadFile("workspace-input"); err != nil || string(data) != "allowed" {
			return 83
		}
		if err := os.WriteFile("workspace-output", []byte("done"), 0600); err != nil {
			return 84
		}
		call, err := http.NewRequest(http.MethodPost, request.MCP.URL, nil)
		if err != nil {
			return 85
		}
		call.Header.Set("Authorization", "Bearer "+request.MCP.Token)
		client := http.Client{Timeout: 4 * time.Second}
		response, err := client.Do(call)
		if err != nil {
			return 86
		}
		_ = response.Body.Close()
		if response.StatusCode != http.StatusNoContent {
			return 87
		}
		cut := len(request.MCP.Token) / 2
		send("delta", "ok "+request.MCP.Token[:cut], "")
		send("delta", request.MCP.Token[cut:], "")
		if err := encoder.Encode(frame{
			Version: 1, Type: "done", RequestID: request.RequestID, Status: "succeeded",
			Model: request.MCP.Token, ContextWindow: json.RawMessage(`{"window_tokens":32000}`),
		}); err != nil {
			return 93
		}
		return 0
	case "no-mcp":
		if request.MCP != nil || strings.Contains(string(line), "synthetic-pty-member-token") {
			return 89
		}
		send("delta", "no-mcp", "")
		send("done", "", "succeeded")
		return 0
	case "reply":
		send("delta", "终端成员", "")
		send("delta", "已回复", "")
		send("done", "", "succeeded")
		return 0
	case "sandbox":
		_, readErr := os.ReadFile(request.SystemPrompt)
		host, writeErr := os.OpenFile(request.SystemPrompt, os.O_WRONLY|os.O_TRUNC, 0600)
		if host != nil {
			_ = host.Close()
		}
		privateErr := os.WriteFile("private-output", []byte("ok"), 0600)
		spawnErr := exec.Command("/bin/true").Run()
		send("delta", request.Prompt, "")
		send("delta", fmt.Sprintf("read_denied=%t write_denied=%t private_write=%t fork_denied=%t env_absent=%t",
			hidden(readErr), hidden(writeErr), privateErr == nil, hidden(spawnErr), os.Getenv("AW_PTY_AGENT_FIXTURE_HOST") == ""), "")
		send("done", "", "succeeded")
		return 0
	case "cancel":
		send("delta", "waiting", "")
		time.Sleep(time.Minute)
		return 96
	case "false-success":
		fmt.Println("TASK SUCCEEDED")
		return 0
	case "disconnect":
		for _, fd := range []int{0, 1, 2} {
			_ = unix.Close(fd)
		}
		time.Sleep(200 * time.Millisecond)
		return 0
	case "mismatch":
		send("done", "", "succeeded")
		return 7
	case "stale-request":
		request.RequestID += "-stale"
		send("delta", "must not be delivered", "")
		send("done", "", "succeeded")
		return 0
	case "failed":
		send("done", "", "failed")
		return 1
	case "telemetry":
		if request.PromptCacheKey == "" {
			return 98
		}
		send("delta", "pty-tele-reply", "")
		applied := true
		if err := encoder.Encode(frame{
			Version: 1, Type: "done", RequestID: request.RequestID, Status: "succeeded", Model: "pty-model-1",
			Usage:                 json.RawMessage(`{"input_tokens":18,"cache_read_tokens":6,"output_tokens":9}`),
			ContextWindow:         json.RawMessage(`{"window_tokens":32000,"latest_tokens":24,"basis":"sampled"}`),
			PromptCacheKeyApplied: &applied,
		}); err != nil {
			return 93
		}
		return 0
	case "bad-delta-telemetry":
		if err := encoder.Encode(frame{
			Version: 1, Type: "delta", RequestID: request.RequestID, Text: "chunk",
			Usage: json.RawMessage(`{"input_tokens":1}`),
		}); err != nil {
			return 93
		}
		return 0
	default:
		return 97
	}
}

func hidden(err error) bool {
	return errors.Is(err, os.ErrPermission) || errors.Is(err, os.ErrNotExist)
}
