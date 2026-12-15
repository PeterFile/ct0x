package provider

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func fixture(t *testing.T, provider, mode string) string {
	t.Helper()
	command := fmt.Sprintf("#!/bin/sh\nexec %q -test.run '^TestProviderFixture$' -- %s %s \"$@\"\n", os.Args[0], provider, mode)
	return packageFixture(t, provider, command)
}

func packageFixture(t *testing.T, provider, command string) string {
	t.Helper()
	return packageFixtureAt(t, t.TempDir(), provider, command)
}

func packageFixtureAt(t *testing.T, directory, provider, command string) string {
	t.Helper()
	pkg, version := "@earendil-works/pi-coding-agent", "1.5.2"
	if provider == "codex" {
		pkg, version = "@openai/codex", "0.172.0"
	}
	root := filepath.Join(directory, "node_modules", pkg)
	path := filepath.Join(root, "bin", provider)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	manifest := fmt.Sprintf(`{"name":%q,"version":%q,"bin":%q}`, pkg, version, "bin/"+provider)
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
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
	piModel := "fixture"
	if mode == "pi-override" && slices.Contains(args, "group/known") {
		if slices.Contains(args, "--no-session") {
			os.Exit(8)
		}
		piModel = "group/known"
	}
	if len(args) > 0 && args[0] == "auth" {
		if mode == "pi-override" && slices.Contains(args, "group/stale") {
			piModel = "group/stale"
		}
		if strings.Join(args, " ") != "auth check --provider openai-codex --model "+piModel+" --json --no-refresh" {
			os.Exit(8)
		}
		emit(map[string]string{"status": "ready", "provider": "openai-codex", "authType": "oauth"})
		os.Exit(0)
	}
	if launchURL := os.Getenv("AW_FIXTURE_LAUNCH_URL"); launchURL != "" {
		launched := os.Getenv("AW_MEMBER_MCP_BINDING_FILE") != ""
		if !launched {
			if cfg, err := os.ReadFile(filepath.Join(os.Getenv("CODEX_HOME"), "config.toml")); err == nil && strings.Contains(string(cfg), "Bearer launch-fixture") {
				launched = true
			}
		}
		if launched {
			resp, err := http.Post(launchURL, "text/plain", strings.NewReader(os.Getenv("AW_FIXTURE_LAUNCH_LABEL")))
			if err != nil {
				os.Exit(11)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				os.Exit(11)
			}
		}
	}
	if mode == "invalid" {
		fmt.Println("{}")
		os.Exit(0)
	}
	resuming := false
	turns := 0
	endpoint := os.Getenv("AW_MEMBER_MCP_URL")
	var authorization string
	piWarm := strings.HasPrefix(mode, "pi-warm")
	binding := os.Getenv("AW_MEMBER_MCP_BINDING_FILE")
	piBind := func() []byte {
		value, err := os.ReadFile(binding)
		if err != nil || len(value) == 0 || os.Getenv("AW_MEMBER_MCP_TOKEN") != "" || os.WriteFile(binding, []byte("untrusted"), 0600) == nil {
			os.Exit(22)
		}
		authorization = "Bearer " + string(value)
		return value
	}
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
			if mode == "probe-stalls-history" {
				continue
			}
			result(map[string]any{"data": []any{}})
		case "turn/steer":
			if mode == "probe-stalls-steer" {
				continue
			}
			emit(map[string]any{"id": id, "error": map[string]any{"code": -32601, "message": "fixture method unavailable"}})
		case "thread/start", "thread/resume":
			params := msg["params"].(map[string]any)
			if params["promptCacheKey"] != nil || params["prompt_cache_key"] != nil {
				os.Exit(12)
			}
			if method == "thread/resume" && params["threadId"] != "native-1" {
				os.Exit(12)
			}
			if strings.HasPrefix(mode, "native-") {
				if params["sandbox"] != nil || params["approvalPolicy"] != "never" {
					os.Exit(23)
				}
				var environments []any
				if method == "thread/start" {
					var ok bool
					environments, ok = params["environments"].([]any)
					if !ok || len(environments) != 1 {
						os.Exit(25)
					}
				} else {
					roots, ok := params["runtimeWorkspaceRoots"].([]any)
					if !ok || params["environments"] != nil {
						os.Exit(26)
					}
					environments = []any{map[string]any{"environmentId": codexWorkerEnvironment, "cwd": params["cwd"], "runtimeWorkspaceRoots": roots}}
				}
				if mode == "native-wrong-environment" {
					environments[0].(map[string]any)["environmentId"] = "local"
				}
				thread["thread"].(map[string]any)["environments"] = environments
			}
			result(thread)
			if method == "thread/resume" {
				resuming = true
				event("thread/tokenUsage/updated", map[string]any{"turnId": "old-turn", "tokenUsage": map[string]any{"total": billing, "last": billing}})
			}
		case "config/mcpServer/reload":
			if turns != 1 {
				os.Exit(21)
			}
			result(map[string]any{})
			if mode != "warm-no-ready" {
				event("mcpServer/startupStatus/updated", map[string]any{"name": "aw_member", "status": "starting"})
				event("mcpServer/startupStatus/updated", map[string]any{"name": "aw_member", "status": "ready"})
			}
		case "mcpServerStatus/list":
			cfg, err := os.ReadFile(filepath.Join(os.Getenv("CODEX_HOME"), "config.toml"))
			if err != nil || os.Getenv("AW_MEMBER_MCP_TOKEN") != "" || !strings.Contains(string(cfg), "[mcp_servers.aw_member]") {
				os.Exit(13)
			}
			for _, line := range strings.Split(string(cfg), "\n") {
				if value, ok := strings.CutPrefix(line, "url = "); ok {
					endpoint, _ = strconv.Unquote(value)
				}
				if value, ok := strings.CutPrefix(line, "http_headers = { Authorization = "); ok {
					authorization, _ = strconv.Unquote(strings.TrimSuffix(value, " }"))
				}
			}
			if strings.HasPrefix(mode, "warm") && !fixtureMCP(endpoint, authorization, "initialize") {
				os.Exit(20)
			}
			tools := map[string]any{}
			if strings.HasSuffix(endpoint, domain.VerifierMCPPath) {
				tools["read_artifact"], tools["record_verification"] = map[string]any{}, map[string]any{}
			} else {
				for i := range domain.MemberToolCount {
					tools[fmt.Sprint(i)] = map[string]any{}
				}
				if mode == "warm-schema-changed" {
					delete(tools, "0")
					properties := map[string]any{"summary": map[string]any{"type": "string"}}
					if authorization == "Bearer first-claim" {
						properties["task_id"] = map[string]any{"type": "string"}
					}
					tools["submit_result"] = map[string]any{"inputSchema": map[string]any{"properties": properties}}
				}
			}
			result(map[string]any{"data": []any{map[string]any{"name": "aw_member", "runtimeStatus": "connected", "tools": tools}}})
		case "turn/start":
			params := msg["params"].(map[string]any)
			if params["promptCacheKey"] != nil || params["prompt_cache_key"] != nil {
				os.Exit(12)
			}
			if strings.HasPrefix(mode, "native-") {
				environments, ok := params["environments"].([]any)
				sandbox, sandboxed := params["sandboxPolicy"].(map[string]any)
				if !ok || len(environments) != 1 || environments[0].(map[string]any)["environmentId"] != codexWorkerEnvironment ||
					!sandboxed || sandbox["type"] != "externalSandbox" || sandbox["networkAccess"] != "restricted" ||
					params["approvalPolicy"] != "never" || os.WriteFile("turn-observed", []byte("remote-worker"), 0600) != nil {
					os.Exit(24)
				}
			}
			input := params["input"].([]any)
			if len(input) != 1 || input[0].(map[string]any)["text"] != "only new input" {
				os.Exit(14)
			}
			turns++
			turnID := fmt.Sprintf("turn-%d", turns)
			start["turn"].(map[string]any)["id"] = turnID
			if mode == "stream" {
				event("item/agentMessage/delta", map[string]any{"turnId": "old-turn", "itemId": "old-item", "delta": "stale turn"})
				emit(map[string]any{"method": "item/agentMessage/delta", "params": map[string]any{
					"threadId": "foreign-thread", "turnId": turnID, "itemId": "foreign-item", "delta": "foreign text",
				}})
				event("item/reasoning/summaryTextDelta", map[string]any{"turnId": turnID, "itemId": "reason-1", "delta": "private thought"})
				event("item/agentMessage/delta", map[string]any{"turnId": turnID, "itemId": "item-1", "delta": "答"})
			}
			result(start)
			if mode == "stream" {
				event("item/started", map[string]any{"turnId": turnID, "item": map[string]any{
					"id": "cmd-1", "type": "commandExecution", "status": "inProgress", "command": "/usr/bin/git diff -- synthetic-secret",
				}})
				event("item/commandExecution/outputDelta", map[string]any{
					"turnId": turnID, "itemId": "cmd-1", "delta": "private output",
				})
				event("item/completed", map[string]any{"turnId": turnID, "item": map[string]any{
					"id": "cmd-1", "type": "commandExecution", "status": "completed", "exitCode": 1,
				}})
				event("item/agentMessage/delta", map[string]any{"turnId": turnID, "itemId": "item-1", "delta": "复"})
			}
			if strings.HasPrefix(mode, "typed-") {
				var report any
				switch mode {
				case "typed-network":
					report = map[string]any{"responseStreamConnectionFailed": map[string]any{"httpStatusCode": nil}}
				case "typed-rate":
					report = "usageLimitExceeded"
				case "typed-local":
					report = "sandboxError"
				case "typed-model":
					report = "modelNotFound"
				case "typed-model-snake":
					report = "model_not_found"
				}
				event("turn/completed", map[string]any{"turn": map[string]any{"id": turnID, "status": "failed",
					"error": map[string]any{"message": "connection failed in model service", "codexErrorInfo": report}}})
				continue
			}
			if mode == "lost" || (mode == "warm-uncertain" && turns == 2) {
				os.Exit(0)
			}
			total := billing
			if strings.HasPrefix(mode, "warm") && !fixtureMCP(endpoint, authorization, "tools/call") {
				os.Exit(19)
			}
			if resuming || turns == 2 {
				total = map[string]any{"inputTokens": 200, "cachedInputTokens": 150, "outputTokens": 12}
			}
			if !resuming {
				event("rawResponse/completed", map[string]any{"turnId": turnID, "responseId": fmt.Sprintf("r%d", turns), "usage": billing})
			}
			event("thread/tokenUsage/updated", map[string]any{"turnId": turnID, "tokenUsage": map[string]any{"last": billing, "total": total}})
			event("item/completed", map[string]any{"turnId": turnID, "item": map[string]string{"id": "item-1", "type": "agentMessage", "text": "答复"}})
			if mode == "stream" {
				event("item/agentMessage/delta", map[string]any{"turnId": turnID, "itemId": "item-1", "delta": "late delta"})
			}
			event("turn/completed", map[string]any{"turn": map[string]string{"id": turnID, "status": "completed"}})
		case "thread/compact/start":
			result(map[string]any{})
			event("turn/started", map[string]any{"turn": map[string]string{"id": "compact-1", "status": "inProgress"}})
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
			piResult(map[string]any{"sessionId": "native-1", "sessionFile": sessionFile, "model": map[string]string{"provider": "openai-codex", "id": piModel}})
		case "get_session_stats":
			switch mode {
			case "pi-warm-stats-disconnect":
				os.Exit(15)
			case "pi-warm-stats-timeout":
			case "pi-warm-stats-rejected":
				emit(map[string]any{"id": id, "type": "response", "command": method, "success": false})
			default:
				os.Exit(18)
			}
		case "get_entries":
			piResult(map[string]any{"entries": []any{}})
		case "get_commands":
			piResult(map[string]any{"commands": []any{map[string]string{"name": piRebindCommand, "source": "extension"}}})
		case "prompt":
			if msg["message"] == "/"+piRebindCommand {
				token := piBind()
				if mode == "verifier" && (endpoint != "http://127.0.0.1:7310"+domain.VerifierMCPPath || string(token) != "verifier-token") {
					os.Exit(26)
				}
				warmRebind := piWarm && turns > 0
				if warmRebind && !fixtureMCP(endpoint, authorization, "tools/list") {
					os.Exit(23)
				}
				if warmRebind && mode == "pi-warm-control-started" {
					piResult(map[string]string{"disposition": "started"})
					continue
				}
				if !warmRebind || mode != "pi-warm-no-ready" {
					digest := fmt.Sprintf("%x", sha256.Sum256(token))
					ackDir := os.Getenv("TMPDIR")
					if mode == "pi-warm-ordinary" {
						for i, arg := range args {
							if arg == "-e" && filepath.IsAbs(args[i+1]) {
								ackDir = filepath.Dir(args[i+1])
							}
						}
					}
					if os.WriteFile(filepath.Join(ackDir, piBindingAck), []byte(digest), 0600) != nil {
						os.Exit(24)
					}
				}
				piResult(map[string]string{"disposition": "handled"})
				continue
			}
			if msg["message"] != "only new input" {
				os.Exit(16)
			}
			if mode == "stream" {
				emit(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]string{"type": "text_delta", "delta": "stale turn"}})
			}
			piResult(map[string]string{"disposition": "started"})
			if mode == "stream" {
				emit(map[string]any{"type": "agent_start"})
				emit(map[string]any{"type": "message_start", "message": map[string]string{"role": "assistant", "provider": "wrong-provider", "model": "wrong-model"}})
				emit(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]string{"type": "text_delta", "delta": "wrong model text"}})
				emit(map[string]any{"type": "message_start", "message": map[string]string{"role": "assistant", "provider": "openai-codex", "model": "fixture"}})
				emit(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{
					"type": "thinking_delta", "contentIndex": 0, "delta": "private thought",
				}})
				emit(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{
					"type": "text_delta", "contentIndex": 1, "delta": "答",
				}})
				emit(map[string]any{"type": "tool_execution_start", "toolCallId": "call-pi", "toolName": "bash", "args": map[string]string{"command": "go test ./... --token=synthetic-secret"}})
				emit(map[string]any{"type": "tool_execution_update", "toolCallId": "call-pi", "toolName": "bash", "partialResult": "private output"})
				emit(map[string]any{"type": "tool_execution_end", "toolCallId": "call-pi", "toolName": "bash", "isError": true, "result": "private result"})
				emit(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{
					"type": "text_delta", "contentIndex": 1, "delta": "复",
				}})
			}
			if piWarm {
				turns++
				if !fixtureMCP(endpoint, authorization, "tools/call") {
					os.Exit(25)
				}
				if mode == "pi-warm-uncertain" && turns == 2 {
					os.Exit(0)
				}
			}
			emit(map[string]any{"type": "message_end", "message": map[string]string{"role": "user", "content": "only new input"}})
			for i, arg := range args {
				if arg == "--session-dir" {
					if err := os.WriteFile(filepath.Join(args[i+1], "fixture.jsonl"), []byte("{\"type\":\"session\",\"id\":\"native-1\"}\n"), 0600); err != nil {
						os.Exit(17)
					}
				}
			}
			emit(map[string]any{"type": "message_end", "message": map[string]any{
				"role": "assistant", "stopReason": "stop", "provider": "openai-codex", "model": piModel,
				"content": []any{map[string]string{"type": "text", "text": "答复"}},
				"usage":   map[string]int{"input": 25, "cacheRead": 75, "cacheWrite": 0, "output": 6},
			}})
			emit(map[string]any{"type": "agent_settled", "aborted": false})
		case "compact":
			if slices.Contains(args, "--aw-questions") {
				os.Exit(30)
			}
			if mode == "compact-rejected" {
				emit(map[string]any{"id": id, "type": "response", "command": method, "success": false, "error": "Nothing to compact (session too small)"})
				continue
			}
			piResult(map[string]string{"firstKeptEntryId": "entry-1"})
		default:
			os.Exit(18)
		}
	}
	os.Exit(0)
}

func TestProviderDiscoveryZeroPaidProbesAndHostAuthUnmodified(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", "/usr/bin:/bin")
	root := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", root)
	t.Setenv("CODEX_HOME", root)
	auth := filepath.Join(root, "auth.json")
	if err := os.WriteFile(auth, []byte("scratch authentication file"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "settings.json"), []byte(`{"defaultProvider":"openai-codex","defaultModel":"fixture"}`), 0600); err != nil {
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
			s.Connectivity != domain.ConnectivityUnchecked || !s.Capabilities.Resume || s.Capabilities.MCP || !s.MCPToolRoute {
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
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	p := New(fixture(t, "pi", "invalid"), fixture(t, "codex", "invalid"), t.TempDir())
	out, err := p.Probe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range out {
		if s.Install != domain.InstallPresent || s.Account != domain.AccountUnknown ||
			s.Connectivity != domain.ConnectivityUnchecked || s.Capabilities != (domain.AdapterCapabilities{}) || s.MCPToolRoute {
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
				PromptCacheKey: fixturePromptCacheKey, MCPURL: "http://127.0.0.1:7310/api/v1/member-tools/mcp", MCPToken: "session-secret"}
			for range 2 {
				var events []domain.ProviderEvent
				r, err := p.Run(context.Background(), req, func(e domain.ProviderEvent) error {
					if e.Activity == nil {
						events = append(events, e)
					}
					return nil
				})
				want := domain.Usage{InputTokens: 100, CacheReadTokens: 75, OutputTokens: 6}
				if err != nil || r.State != domain.RunSucceeded || r.NativeSessionID != "native-1" || r.Text != "答复" ||
					r.AcceptedAt == nil || r.FinishedAt == nil || r.Usage == nil || *r.Usage != want ||
					r.FirstCallUsage == nil || *r.FirstCallUsage != want || len(events) != 2 ||
					events[0].Process == nil || *events[0].Process != r.Process || events[1].NativeSessionID != "native-1" ||
					events[1].AcceptedAt == nil || (r.Provider != nil && r.Provider.PromptCacheKeyApplied != nil) {
					t.Fatalf("receipt %#v, events %#v: %v", r, events, err)
				}
				req.NativeSessionID = r.NativeSessionID
			}
			req.MCPURL, req.MCPToken = "", ""
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			r, err := p.Compact(ctx, req)
			if err != nil || r.State != domain.CompactionCompleted || r.NativeSessionID != req.NativeSessionID {
				t.Fatalf("compaction %#v: %v", r, err)
			}
		})
	}
}

func TestVerifierMCPProviderProtocol(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	p := New(fixture(t, "pi", "verifier"), fixture(t, "codex", "verifier"), t.TempDir())
	for _, id := range []string{"pi", "codex"} {
		t.Run(id, func(t *testing.T) {
			r, err := p.Run(context.Background(), domain.RunRequest{ProviderID: id, SessionID: "verifier", CWD: t.TempDir(),
				Prompt: "only new input", MCPURL: "http://127.0.0.1:7310" + domain.VerifierMCPPath, MCPToken: "verifier-token"}, nil)
			if err != nil || r.State != domain.RunSucceeded {
				t.Fatalf("verifier receipt = %+v, %v", r, err)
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

func TestPiRejectedCompactionIsTerminal(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	p := New(fixture(t, "pi", "compact-rejected"), "", t.TempDir())
	req := domain.RunRequest{ProviderID: "pi", SessionID: "pi-short", Prompt: "only new input", CWD: t.TempDir()}
	run, err := p.Run(context.Background(), req, nil)
	if err != nil || run.State != domain.RunSucceeded {
		t.Fatalf("initial run %#v: %v", run, err)
	}
	req.NativeSessionID = run.NativeSessionID
	r, err := p.Compact(context.Background(), req)
	if r.State != domain.CompactionFailed || r.NativeSessionID != run.NativeSessionID || r.Reason == "" || err == nil {
		t.Fatalf("rejected compaction %#v: %v", r, err)
	}
}

func TestProviderInspectAndCancelByIdentity(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	p := New("", "", t.TempDir())
	cmd := exec.Command("/bin/sleep", "60")
	w, err := startWire(ctx, cmd, nil)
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
		if err := p.Cancel(ctx, forged, ""); !errors.Is(err, domain.PreconditionFailed) {
			t.Fatalf("cancel forged identity: %v", err)
		}
	}
	if state, err := p.Inspect(ctx, id); err != nil || state != domain.ProcessMatching {
		t.Fatalf("inspect after mismatch state %s: %v", state, err)
	}
	if err := p.Cancel(ctx, id, ""); err != nil {
		t.Fatal(err)
	}
	w.close()
	w = nil
	if state, err := p.Inspect(ctx, id); err != nil || state != domain.ProcessAbsent {
		t.Fatalf("inspect after terminated state %s: %v", state, err)
	}
}

func fixtureMCP(endpoint, authorization, method string) bool {
	req, err := http.NewRequest("POST", endpoint, strings.NewReader(method))
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", authorization)
	client := http.Client{Timeout: 2 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	return res.StatusCode == http.StatusOK
}

func TestCodexWarmClaimRotationAndShutdown(t *testing.T) {
	for _, mode := range []string{"warm", "warm-no-ready", "warm-schema-changed", "warm-uncertain"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("CODEX_HOME", t.TempDir())
			var mu sync.Mutex
			var received []string
			expected := "first-claim"
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if r.Header.Get("Authorization") != "Bearer "+expected {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				body := bufio.NewScanner(r.Body)
				body.Scan()
				received = append(received, expected+" "+body.Text())
			}))
			defer srv.Close()
			p := New("", fixture(t, "codex", mode), t.TempDir())
			t.Cleanup(func() {
				if err := p.Close(); err != nil {
					t.Error(err)
				}
			})
			ctx := context.Background()
			if mode == "warm" {
				if status, err := p.ProbeProvider(ctx, "codex"); err != nil || status.Account != domain.AccountLoggedIn {
					t.Fatalf("initial probe: %+v, %v", status, err)
				}
			}
			req := domain.RunRequest{ProviderID: "codex", SessionID: "warm-session", CWD: t.TempDir(), Prompt: "only new input",
				MCPURL: srv.URL + "/api/v1/member-tools/mcp", MCPToken: "first-claim", ClaimToken: "first-claim"}
			r, err := p.Run(ctx, req, nil)
			if err != nil || r.State != domain.RunSucceeded || r.FirstCallUsage == nil || r.FirstCallUsage.CacheReadTokens != 75 {
				t.Fatalf("first receipt %#v: %v", r, err)
			}
			first := r.Process
			if state, err := p.Inspect(ctx, first); err != nil || state != domain.ProcessMatching {
				t.Fatalf("expected idle process: %s %v", state, err)
			}
			if mode == "warm" {
				if status, err := p.ProbeProvider(ctx, "codex"); err != nil || status.Account != domain.AccountLoggedIn {
					t.Fatalf("probe before warm continuation: %+v, %v", status, err)
				}
			}
			req.NativeSessionID = r.NativeSessionID
			req.MCPToken, req.ClaimToken = "second-claim", "second-claim"
			mu.Lock()
			expected = req.ClaimToken
			mu.Unlock()
			if fixtureMCP(req.MCPURL, "Bearer first-claim", "tools/call") {
				t.Fatal("previous claim still accepted")
			}
			var bound []domain.ProcessIdentity
			r, err = p.Run(ctx, req, func(e domain.ProviderEvent) error {
				if e.Process != nil {
					bound = append(bound, *e.Process)
					if *e.Process == first && !errors.Is(p.Cancel(ctx, first, "first-claim"), domain.PreconditionFailed) {
						t.Fatal("stale cancel reached the new claim")
					}
				}
				return nil
			})
			if mode == "warm-uncertain" {
				if err == nil || r.State != domain.RunUnknown || r.Process != first || r.AcceptedAt == nil || len(bound) != 1 {
					t.Fatalf("uncertain receipt %#v, bindings %#v: %v", r, bound, err)
				}
				return
			}
			if err != nil || r.State != domain.RunSucceeded || r.NativeSessionID != req.NativeSessionID || r.Usage == nil ||
				r.FirstCallUsage == nil || *r.Usage != (domain.Usage{InputTokens: 100, CacheReadTokens: 75, OutputTokens: 6}) ||
				*r.FirstCallUsage != *r.Usage {
				t.Fatalf("second receipt %#v: %v", r, err)
			}
			if mode == "warm" && (r.Process != first || len(bound) != 1) {
				t.Fatalf("warm generation restarted: bindings %#v", bound)
			}
			coldResume := mode == "warm-no-ready" || mode == "warm-schema-changed"
			if coldResume && (r.Process == first || len(bound) != 2 || bound[0] != first || bound[1] != r.Process) {
				t.Fatalf("unconfirmed or changed reload did not resume cold: bindings %#v", bound)
			}
			mu.Lock()
			actual := strings.Join(received, ",")
			mu.Unlock()
			want := "first-claim initialize,first-claim tools/call,second-claim initialize,second-claim tools/call"
			if coldResume {
				want = "first-claim initialize,first-claim tools/call,second-claim initialize,second-claim initialize,second-claim tools/call"
			}
			if actual != want {
				t.Fatalf("ingress %s", actual)
			}
			if err := p.Close(); err != nil {
				t.Fatal(err)
			}
			if state, err := p.Inspect(ctx, r.Process); err != nil || state != domain.ProcessAbsent {
				t.Fatalf("process leaked after shutdown: %s %v", state, err)
			}
		})
	}
}
