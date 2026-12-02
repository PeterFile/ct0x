package provider

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func fixture(t *testing.T, provider, mode string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), provider)
	command := fmt.Sprintf("#!/bin/sh\nexec %q -test.run '^TestProviderFixture$' -- %s %s \"$@\"\n", os.Args[0], provider, mode)
	if err := os.WriteFile(path, []byte(command), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func emit(v any) {
	if err := json.NewEncoder(os.Stdout).Encode(v); err != nil {
		os.Exit(7)
	}
}

func TestProviderFixture(t *testing.T) {
	separator := -1
	for i, arg := range os.Args {
		if arg == "--" {
			separator = i
			break
		}
	}
	if separator < 0 {
		return
	}
	mode := os.Args[separator+2]
	args := os.Args[separator+3:]
	if len(args) == 1 && args[0] == "--version" {
		if os.Args[separator+1] == "codex" {
			fmt.Println("codex-cli 0.172.0")
		} else {
			fmt.Println("1.5.2")
		}
		os.Exit(0)
	}
	if len(args) > 0 && args[0] == "auth" {
		if strings.Join(args, " ") != "auth check --provider openai-codex --json --no-refresh" {
			os.Exit(8)
		}
		emit(map[string]string{"status": "ready", "provider": "openai-codex", "authType": "oauth"})
		os.Exit(0)
	}
	if mode == "invalid" {
		fmt.Println("{}")
		os.Exit(0)
	}
	resuming := false
	scan := bufio.NewScanner(os.Stdin)
	for scan.Scan() {
		var msg map[string]any
		if json.Unmarshal(scan.Bytes(), &msg) != nil {
			os.Exit(9)
		}
		method, _ := msg["method"].(string)
		id := msg["id"]
		if method == "" {
			method, _ = msg["type"].(string)
		}
		result := func(value any) { emit(map[string]any{"id": id, "result": value}) }
		event := func(method string, values map[string]any) {
			values["threadId"] = "native-1"
			emit(map[string]any{"method": method, "params": values})
		}
		piResult := func(value any) {
			emit(map[string]any{"id": id, "type": "response", "command": method, "success": true, "data": value})
		}
		thread := map[string]any{"thread": map[string]any{"id": "native-1", "ephemeral": false, "status": map[string]any{"type": "idle"}}}
		start := map[string]any{"turn": map[string]any{"id": "turn-1", "status": "inProgress"}}
		billing := map[string]any{"inputTokens": 100, "cachedInputTokens": 75, "outputTokens": 6}
		switch method {
		case "initialize":
			result(map[string]string{"userAgent": "fixture"})
		case "initialized":
		case "account/read":
			if msg["params"].(map[string]any)["refreshToken"] != false {
				os.Exit(11)
			}
			result(map[string]any{"account": map[string]string{"type": "chatgpt"}, "requiresOpenaiAuth": true})
		case "thread/list":
			result(map[string]any{"data": []any{}})
		case "thread/start", "thread/resume":
			params := msg["params"].(map[string]any)
			if method == "thread/resume" && params["threadId"] != "native-1" {
				os.Exit(12)
			}
			result(thread)
			if method == "thread/resume" {
				resuming = true
				event("thread/tokenUsage/updated", map[string]any{"turnId": "old-turn", "tokenUsage": map[string]any{"total": billing, "last": billing}})
			}
		case "mcpServerStatus/list":
			tools := map[string]any{}
			for i := range 16 {
				tools[fmt.Sprint(i)] = map[string]any{}
			}
			if os.Getenv("AW_MEMBER_MCP_TOKEN") != "session-secret" ||
				!strings.Contains(strings.Join(args, " "), `mcp_servers.aw_member.bearer_token_env_var="AW_MEMBER_MCP_TOKEN"`) {
				os.Exit(13)
			}
			result(map[string]any{"data": []any{map[string]any{"name": "aw_member", "runtimeStatus": "connected", "tools": tools}}})
		case "turn/start":
			input := msg["params"].(map[string]any)["input"].([]any)
			if len(input) != 1 || input[0].(map[string]any)["text"] != "only new input" {
				os.Exit(14)
			}
			result(start)
			if mode == "lost" {
				os.Exit(0)
			}
			total := billing
			if resuming {
				total = map[string]any{"inputTokens": 200, "cachedInputTokens": 150, "outputTokens": 12}
			} else {
				event("rawResponse/completed", map[string]any{"turnId": "turn-1", "responseId": "r1", "usage": billing})
			}
			event("thread/tokenUsage/updated", map[string]any{"turnId": "turn-1", "tokenUsage": map[string]any{"last": billing, "total": total}})
			event("item/completed", map[string]any{"turnId": "turn-1", "item": map[string]string{"id": "item-1", "type": "agentMessage", "text": "答复"}})
			event("turn/completed", map[string]any{"turn": map[string]string{"id": "turn-1", "status": "completed"}})
		case "thread/compact/start":
			result(map[string]any{})
			event("item/completed", map[string]any{"turnId": "compact-1", "item": map[string]string{"id": "item-1", "type": "contextCompaction"}})
			event("turn/completed", map[string]any{"turn": map[string]string{"id": "compact-1", "status": "completed"}})
		case "get_state":
			sessionFile := ""
			for i, arg := range args {
				if arg == "--session-dir" {
					sessionFile = filepath.Join(args[i+1], "fixture.jsonl")
				}
				if arg == "--session" && args[i+1] != sessionFile {
					os.Exit(15)
				}
			}
			piResult(map[string]any{"sessionId": "native-1", "sessionFile": sessionFile, "model": map[string]string{"provider": "openai-codex", "id": "fixture"}})
		case "get_entries":
			piResult(map[string]any{"entries": []any{}})
		case "prompt":
			if msg["message"] != "only new input" {
				os.Exit(16)
			}
			piResult(map[string]string{"disposition": "started"})
			emit(map[string]any{"type": "message_end", "message": map[string]string{"role": "user", "content": "only new input"}})
			for i, arg := range args {
				if arg == "--session-dir" {
					if err := os.WriteFile(filepath.Join(args[i+1], "fixture.jsonl"), []byte("{\"type\":\"session\",\"id\":\"native-1\"}\n"), 0600); err != nil {
						os.Exit(17)
					}
				}
			}
			emit(map[string]any{"type": "message_end", "message": map[string]any{
				"role": "assistant", "stopReason": "stop",
				"content": []any{map[string]string{"type": "text", "text": "答复"}},
				"usage":   map[string]int{"input": 25, "cacheRead": 75, "cacheWrite": 0, "output": 6},
			}})
			emit(map[string]any{"type": "agent_settled", "aborted": false})
		case "compact":
			piResult(map[string]string{"firstKeptEntryId": "entry-1"})
		default:
			os.Exit(18)
		}
	}
	os.Exit(0)
}

func TestProviderDiscoveryZeroPaidProbesAndHostAuthUnmodified(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", root)
	t.Setenv("CODEX_HOME", root)
	auth := filepath.Join(root, "auth.json")
	if err := os.WriteFile(auth, []byte("scratch authentication file"), 0600); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(auth)
	if err != nil {
		t.Fatal(err)
	}
	p := New(fixture(t, "pi", "ok"), fixture(t, "codex", "ok"), t.TempDir())
	out, err := p.Probe(context.Background())
	if err != nil || len(out) != 2 {
		t.Fatalf("unexpected probe %#v: %v", out, err)
	}
	for _, s := range out {
		if s.Install != domain.InstallPresent || s.Account != domain.AccountLoggedIn ||
			s.Connectivity != domain.ConnectivityUnchecked || !s.Capabilities.Resume {
			t.Fatalf("unexpected probe %#v", s)
		}
	}
	after, err := os.Stat(auth)
	data, readErr := os.ReadFile(auth)
	if err != nil || readErr != nil || before.ModTime() != after.ModTime() || string(data) != "scratch authentication file" {
		t.Fatalf("authentication file changed: %v, %v", err, readErr)
	}
}

func TestProviderCapabilitiesDefaultFalseWithoutProbeEvidence(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	p := New(fixture(t, "pi", "invalid"), fixture(t, "codex", "invalid"), t.TempDir())
	out, err := p.Probe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range out {
		if s.Install != domain.InstallPresent || s.Account != domain.AccountUnknown ||
			s.Connectivity != domain.ConnectivityUnchecked || s.Capabilities != (domain.AdapterCapabilities{}) {
			t.Fatalf("invented evidence %#v", s)
		}
	}
}

func TestProviderNativeSessionResumeAndReceipt(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	p := New(fixture(t, "pi", "ok"), fixture(t, "codex", "ok"), t.TempDir())
	for _, id := range []string{"pi", "codex"} {
		t.Run(id, func(t *testing.T) {
			req := domain.RunRequest{ProviderID: id, SessionID: "s-1", Prompt: "only new input", CWD: t.TempDir(),
				MCPURL: "http://127.0.0.1:7310/api/v1/member-tools/mcp", MCPToken: "session-secret"}
			for range 2 {
				var events []domain.ProviderEvent
				r, err := p.Run(context.Background(), req, func(e domain.ProviderEvent) error {
					events = append(events, e)
					return nil
				})
				want := domain.Usage{InputTokens: 100, CacheReadTokens: 75, OutputTokens: 6}
				if err != nil || r.State != domain.RunSucceeded || r.NativeSessionID != "native-1" || r.Text != "答复" ||
					r.AcceptedAt == nil || r.FinishedAt == nil || r.Usage == nil || *r.Usage != want ||
					r.FirstCallUsage == nil || *r.FirstCallUsage != want || len(events) != 2 ||
					events[0].Process == nil || *events[0].Process != r.Process || events[1].NativeSessionID != "native-1" ||
					events[1].AcceptedAt == nil {
					t.Fatalf("receipt %#v, events %#v: %v", r, events, err)
				}
				req.NativeSessionID = r.NativeSessionID
			}
			r, err := p.Compact(context.Background(), req)
			if err != nil || r.State != domain.CompactionCompleted || r.NativeSessionID != req.NativeSessionID {
				t.Fatalf("compaction %#v: %v", r, err)
			}
		})
	}
}

func TestProviderAcceptedDisconnectRemainsUnknown(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	p := New("", fixture(t, "codex", "lost"), t.TempDir())
	r, err := p.Run(context.Background(), domain.RunRequest{ProviderID: "codex", SessionID: "s-1", Prompt: "only new input", CWD: t.TempDir()}, nil)
	if err == nil || r.State != domain.RunUnknown || r.AcceptedAt == nil || r.FinishedAt != nil || r.Process.PID <= 1 {
		t.Fatalf("receipt %#v: %v", r, err)
	}
}

func TestProviderInspectAndCancelByIdentity(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	p := New("", "", t.TempDir())
	cmd := exec.Command("/bin/sleep", "60")
	w, err := startWire(ctx, cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if w != nil {
			w.close()
		}
	}()
	id := w.identity
	if state, err := p.Inspect(ctx, id); err != nil || state != domain.ProcessMatching {
		t.Fatalf("inspect live state %s: %v", state, err)
	}
	for _, forged := range []domain.ProcessIdentity{
		{PID: id.PID, PGID: id.PGID, StartedAt: "reused", BootID: id.BootID},
		{PID: id.PID, PGID: id.PGID, StartedAt: id.StartedAt, BootID: "other-boot"},
		{PID: id.PID, PGID: id.PGID + 1, StartedAt: id.StartedAt, BootID: id.BootID},
	} {
		if err := p.Cancel(ctx, forged); !errors.Is(err, domain.PreconditionFailed) {
			t.Fatalf("cancel forged identity: %v", err)
		}
	}
	if state, err := p.Inspect(ctx, id); err != nil || state != domain.ProcessMatching {
		t.Fatalf("inspect after mismatch state %s: %v", state, err)
	}
	if err := p.Cancel(ctx, id); err != nil {
		t.Fatal(err)
	}
	w.close()
	w = nil
	if state, err := p.Inspect(ctx, id); err != nil || state != domain.ProcessAbsent {
		t.Fatalf("inspect after terminated state %s: %v", state, err)
	}
}
