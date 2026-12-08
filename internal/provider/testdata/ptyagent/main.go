package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"time"

	"golang.org/x/sys/unix"
)

type input struct {
	Version        int    `json:"version"`
	RequestID      string `json:"request_id"`
	Prompt         string `json:"prompt"`
	SystemPrompt   string `json:"system_prompt"`
	Model          string `json:"model"`
	PromptCacheKey string `json:"prompt_cache_key"`
}

type frame struct {
	Version               int             `json:"version"`
	Type                  string          `json:"type"`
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
	send("ready", "", "")
	reader := bufio.NewReader(os.Stdin)
	line, err := reader.ReadBytes('\n')
	if err != nil {
		return 94
	}
	if json.Unmarshal(line, &request) != nil || request.Version != 1 || request.RequestID == "" {
		return 95
	}
	switch request.Model {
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
