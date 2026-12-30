package provider

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestBrowserProtectedTurn(t *testing.T) {
	for _, tc := range []struct {
		mode           string
		state          domain.RunState
		accepted, used bool
	}{
		{"ok", domain.RunSucceeded, true, true},
		{"denied", domain.RunNotStarted, false, false},
		{"unconfined", domain.RunNotStarted, false, false},
		{"reloadable", domain.RunNotStarted, false, false},
		{"unarmed", domain.RunNotStarted, false, false},
		{"changed", domain.RunNotStarted, false, false},
		{"changed-after-review", domain.RunNotStarted, false, false},
		{"revoked-at-write", domain.RunNotStarted, false, false},
		{"wrong-model", domain.RunNotStarted, false, false},
		{"network", domain.RunNotStarted, false, false},
		{"lost", domain.RunUnknown, false, false},
		{"after-ack", domain.RunUnknown, true, true},
		{"tool", domain.RunUnknown, true, true},
		{"rerouted", domain.RunUnknown, true, true},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			dir := t.TempDir()
			command := exec.Command(os.Args[0], "-test.run=^TestBrowserModelProcess$")
			command.Dir = dir
			command.Env = []string{"AW_BROWSER_FIXTURE=" + tc.mode, "GORACE=atexit_sleep_ms=0"}
			command.Stderr = os.Stderr
			current := true
			prepare := func(context.Context) (routeLaunch, error) {
				return routeLaunch{command: command, dir: dir, sealBrowserLogin: func() bool { return tc.mode != "reloadable" }, authorizeBrowser: func() bool { return tc.mode != "unarmed" }, kernel: tc.mode != "unconfined", current: func() bool { return current }, cleanup: func() {}}, nil
			}
			starts, acks, calls := 0, 0, 0
			event := func(e domain.ProviderEvent) error {
				if e.Process != nil {
					starts++
				}
				if e.AcceptedAt != nil {
					acks++
				}
				if e.Selection.ID != "codex" || e.NativeSessionID != "" || e.Activity != nil {
					return domain.Forbidden
				}
				return nil
			}
			dispatch := func(ctx context.Context, ready func() bool, send domain.BrowserSend) error {
				calls++
				if starts != 1 || calls != 1 || acks != 0 {
					return domain.Invalid
				}
				if tc.mode == "denied" {
					return domain.Forbidden
				}
				if tc.mode == "changed" {
					current = false
				}
				if !ready() {
					return domain.PreconditionFailed
				}
				if tc.mode == "changed-after-review" {
					current = false
				}
				return send("controlled-selection", func(write func() error) error {
					if tc.mode == "revoked-at-write" {
						return domain.Forbidden
					}
					return write()
				})
			}
			r, err := runProtectedBrowser(ctx, domain.RunRequest{Model: "test-model", ThinkingLevel: "medium"}, domain.ProviderSelection{ID: "codex"}, prepare, dispatch, event)
			if r.State != tc.state || (r.AcceptedAt != nil) != tc.accepted || (r.Accounting != nil) != tc.used || (acks == 1) != tc.accepted || r.NativeSessionID != "" || calls > 1 {
				t.Fatalf("wrong receipt state=%s accepted=%v usage=%v sends=%d err=%v", r.State, r.AcceptedAt != nil, r.Accounting != nil, calls, err)
			}
			if tc.used && (r.Usage == nil || r.Usage.InputTokens != 17 || r.Usage.OutputTokens != 6) {
				t.Fatal("missing usage")
			}
			if tc.state == domain.RunSucceeded && (err != nil || r.Text != "controlled response" || r.BoundaryEnforcement != domain.BoundaryEnforced || r.Provider == nil || r.Provider.Trust != domain.OSKernelSandbox || r.Process.PID < 2) {
				t.Fatal("missing successful proof")
			}
			if tc.mode == "denied" && !errors.Is(err, domain.Forbidden) {
				t.Fatal("refusal ignored")
			}
			if tc.mode != "unconfined" && (command.ProcessState == nil || !command.ProcessState.Success()) {
				t.Fatal("controlled CLI refused request")
			}
		})
	}
}

func TestBrowserModelProcess(t *testing.T) {
	mode := os.Getenv("AW_BROWSER_FIXTURE")
	if mode == "" {
		return
	}
	out := json.NewEncoder(os.Stdout)
	scan := bufio.NewScanner(os.Stdin)
	for scan.Scan() {
		var f codexFrame
		if json.Unmarshal(scan.Bytes(), &f) != nil {
			t.Fatal("invalid request")
		}
		reply := func(value any) {
			if err := out.Encode(map[string]any{"id": f.ID, "result": value}); err != nil {
				t.Fatal(err)
			}
		}
		switch f.Method {
		case "initialize":
			reply(map[string]string{"userAgent": "test"})
		case "initialized":
		case "environment/info":
			out.Encode(map[string]any{"id": f.ID, "error": map[string]any{"code": -32600, "message": "unknown environment id `local`"}})
		case "account/read":
			reply(map[string]any{"account": map[string]string{"type": "chatgpt"}, "requiresOpenaiAuth": true})
		case "thread/start":
			var request struct {
				Model, CWD   string
				Ephemeral    bool
				Environments []any
			}
			if json.Unmarshal(f.Params, &request) != nil || request.Model != "test-model" || !request.Ephemeral || request.Environments == nil || len(request.Environments) != 0 || strings.Contains(string(f.Params), "controlled-selection") {
				t.Fatal("unexpected context in thread/start")
			}
			model := request.Model
			if mode == "wrong-model" {
				model = "other"
			}
			reply(map[string]any{"model": model, "modelProvider": browserModelProvider, "sandbox": map[string]any{"type": "readOnly", "networkAccess": mode == "network"}, "thread": map[string]any{"id": "fresh", "model": model, "cwd": request.CWD, "ephemeral": true, "environments": []string{}, "status": map[string]string{"type": "idle"}}})
		case "turn/start":
			switch mode {
			case "denied", "unconfined", "reloadable", "unarmed", "changed", "changed-after-review", "revoked-at-write", "wrong-model", "network":
				t.Fatal("unexpected delivery")
			}
			var req struct {
				ThreadID, Effort string
				Environments     []any
				Input            []struct{ Text string }
			}
			if json.Unmarshal(f.Params, &req) != nil || req.ThreadID != "fresh" || req.Effort != "medium" || req.Environments == nil || len(req.Environments) != 0 || len(req.Input) != 1 || req.Input[0].Text != "controlled-selection" {
				t.Fatal("unexpected final input")
			}
			if mode == "lost" {
				return
			}
			reply(json.RawMessage(`{"turn":{"id":"one","status":"inProgress"}}`))
			out.Encode(json.RawMessage(`{"method":"thread/tokenUsage/updated","params":{"threadId":"fresh","turnId":"one","tokenUsage":{"total":{"inputTokens":17,"cachedInputTokens":3,"outputTokens":6}}}}`))
			if mode == "after-ack" {
				return
			}
			if mode == "rerouted" {
				out.Encode(json.RawMessage(`{"method":"model/rerouted","params":{"threadId":"fresh","turnId":"one","toModel":"other"}}`))
			}
			kind := "agentMessage"
			if mode == "tool" {
				kind = "commandExecution"
			}
			out.Encode(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": "fresh", "turn": map[string]any{"id": "one", "status": "completed", "items": []any{map[string]string{"type": kind, "text": "controlled response"}}}}})
			return
		default:
			t.Fatal("unexpected method")
		}
	}
}
