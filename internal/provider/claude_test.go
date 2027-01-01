package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/proc"
)

func claudeTestPipeWire(t *testing.T, frames []string) (*wire, func() string) {
	t.Helper()
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
	})
	var sentBuf strings.Builder
	var mu sync.Mutex
	go func() {
		raw, _ := io.ReadAll(stdinR)
		mu.Lock()
		sentBuf.Write(raw)
		mu.Unlock()
	}()
	go func() {
		for _, f := range frames {
			_, _ = io.WriteString(stdoutW, f+"\n")
		}
		_ = stdoutW.Close()
	}()
	incoming := make(chan json.RawMessage, 32)
	done := make(chan struct{})
	w := &wire{ctx: t.Context(), input: stdinW, output: stdoutR, incoming: incoming, done: done}
	go func() {
		defer close(incoming)
		dec := json.NewDecoder(stdoutR)
		for {
			var raw json.RawMessage
			if dec.Decode(&raw) != nil {
				return
			}
			select {
			case incoming <- raw:
			case <-done:
				return
			}
		}
	}()
	return w, func() string {
		mu.Lock()
		defer mu.Unlock()
		return sentBuf.String()
	}
}

func TestClaudeProtocolStreamingUsageContextAndCacheFallback(t *testing.T) {
	frames := []string{
		`{"type":"system","subtype":"init","session_id":"claude-sess-1"}`,
		`{"type":"control_response","response":{"subtype":"success","request_id":"init","response":{"claude_code_version":"2.1.331","account":{"tokenSource":"env","apiProvider":"firstParty"}}}}`,
		`{"type":"assistant","session_id":"claude-sess-1","message":{"model":"claude-sonnet-4-6","usage":{"input_tokens":50,"cache_read_input_tokens":20,"cache_creation_input_tokens":10,"output_tokens":5},"content":[{"type":"thinking","thinking":"..."},{"type":"tool_use","id":"call-1","name":"Read","input":{"file_path":"` + t.TempDir() + `/a.go"}},{"type":"text","text":"已完成检查"}]}}`,
		`{"type":"user","session_id":"claude-sess-1","message":{"content":[{"type":"tool_result","tool_use_id":"call-1","is_error":false}]}}`,
		`{"type":"result","subtype":"success","session_id":"claude-sess-1","is_error":false,"result":"已完成检查","usage":{"input_tokens":100,"cache_read_input_tokens":40,"cache_creation_input_tokens":10,"output_tokens":15},"modelUsage":{"claude-sonnet-4-6":{"inputTokens":100,"outputTokens":15,"cacheReadInputTokens":40,"cacheCreationInputTokens":10,"contextWindow":200000}}}`,
	}
	w, _ := claudeTestPipeWire(t, frames)
	var phases []domain.LivePhase
	var toolStates []domain.LiveToolState
	var acceptedSession string
	sink := activitySink{
		token: "secret-mcp-tok",
		event: func(e domain.ProviderEvent) error {
			if e.Activity != nil {
				if e.Activity.Phase != "" {
					phases = append(phases, e.Activity.Phase)
				}
				if e.Activity.Tool != nil {
					toolStates = append(toolStates, e.Activity.Tool.State)
				}
			}
			return nil
		},
	}
	conn := claudeConnection{
		w:        w,
		activity: &sink,
		hasClaim: func(s string) bool { return strings.Contains(s, "claim-xyz") },
		accept: func(sessionID string) error {
			acceptedSession = sessionID
			return nil
		},
	}
	info, err := conn.initialize()
	if err != nil || info.Version != "2.1.331" || info.TokenSource != "env" || info.SessionID != "claude-sess-1" {
		t.Fatalf("initialize = %+v, err = %v", info, err)
	}
	res, err := conn.runTurn(domain.RunRequest{Prompt: "检查代码", ContextGeneration: "gen-1"})
	if err != nil || res.state != domain.RunSucceeded || res.text != "已完成检查" || acceptedSession != "claude-sess-1" {
		t.Fatalf("runTurn = %+v, accepted=%q, err = %v", res, acceptedSession, err)
	}
	if res.usage == nil || res.usage.InputTokens != 150 || res.usage.CacheReadTokens != 40 || res.usage.OutputTokens != 15 {
		t.Fatalf("usage = %+v, want input=150 cacheRead=40 output=15", res.usage)
	}
	if res.contextWindow == nil || res.contextWindow.WindowTokens != 200000 ||
		res.contextWindow.Model != "claude-sonnet-4-6" || res.contextWindow.Generation != "gen-1" ||
		res.contextWindow.LatestTokens == nil || *res.contextWindow.LatestTokens != 80 {
		t.Fatalf("contextWindow = %+v", res.contextWindow)
	}
	if !slices.Equal(phases, []domain.LivePhase{domain.LiveThinking, domain.LiveWorking, domain.LiveResponding, domain.LiveWorking}) ||
		!slices.Equal(toolStates, []domain.LiveToolState{domain.LiveToolRunning, domain.LiveToolSucceeded}) {
		t.Fatalf("phases=%v toolStates=%v", phases, toolStates)
	}

	errFrames := []string{
		`{"type":"control_response","response":{"subtype":"success","request_id":"init","response":{"claude_code_version":"2.1.331"}}}`,
		`{"type":"result","subtype":"error_during_execution","session_id":"claude-sess-2","is_error":true,"result":"400 invalid_request_error: prompt_cache_key: Extra inputs are not permitted"}`,
	}
	ew, _ := claudeTestPipeWire(t, errFrames)
	eConn := claudeConnection{w: ew}
	if _, err := eConn.initialize(); err != nil {
		t.Fatalf("error-case init failed: %v", err)
	}
	eRes, err := eConn.runTurn(domain.RunRequest{Prompt: "hi"})
	if err != nil || eRes.state != domain.RunFailed || !eRes.promptCacheRejected {
		t.Fatalf("expected promptCacheRejected=true on prompt_cache_key error, got %+v err=%v", eRes, err)
	}
}

func TestClaudeHostConfigAndCacheKeyFallback(t *testing.T) {
	cfgDir := t.TempDir()
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)
	t.Setenv("ANTHROPIC_BASE_URL", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")

	settingsPath := filepath.Join(cfgDir, "settings.json")
	if err := os.WriteFile(settingsPath, []byte(`{"env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:3425","ANTHROPIC_AUTH_TOKEN":"synthetic-token"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := inspectClaudeHostConfig()
	if cfg.settingsReal == "" || !cfg.settingsHasAuth || cfg.allowKeychain || cfg.loopbackTarget == nil || cfg.loopbackTarget.Port() != "3425" || cfg.defaultFirstParty() {
		t.Fatalf("unexpected claude host cfg = %+v", cfg)
	}

	p := newClaudeDriver(nil, t.TempDir())
	if p.isClaudeCacheKeyRejected("http://127.0.0.1:3425") {
		t.Fatal("cache rejection should default to false")
	}
	p.markClaudeCacheKeyRejected("http://127.0.0.1:3425")
	if !p.isClaudeCacheKeyRejected("http://127.0.0.1:3425") {
		t.Fatal("cache rejection should be remembered per endpoint")
	}
}

func TestProviderProbeDeadlineClosesInheritedOutput(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	started := time.Now()
	cmd := exec.Command("/bin/sh", "-c", "sleep 3 & wait")
	if _, err := runClaudeCapture(ctx, claudeSandboxLaunch{cmd: cmd}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("probe returned %v, want deadline exceeded", err)
	}
	if elapsed := time.Since(started); elapsed >= 2*time.Second {
		t.Fatalf("probe waited on a child that inherited stdout: %s", elapsed)
	}
}

func TestClaudeCacheKeyRejectionAppliesOnlyToLaterRuns(t *testing.T) {
	if !offlineSandboxAvailable() {
		t.Skip("platform sandbox is unavailable")
	}
	cfgDir := t.TempDir()
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)
	t.Setenv("ANTHROPIC_BASE_URL", "http://127.0.0.1:19999")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "synthetic-claude-key")
	t.Setenv("CLAUDE_CODE_EXTRA_BODY", "")
	if err := os.Unsetenv("CLAUDE_CODE_EXTRA_BODY"); err != nil {
		t.Fatal(err)
	}

	scriptDir := t.TempDir()
	modDir := filepath.Join(scriptDir, "node_modules", "@anthropic-ai", "claude-code")
	if err := os.MkdirAll(modDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modDir, "package.json"), []byte(`{"name":"@anthropic-ai/claude-code","version":"2.1.331","bin":{"claude":"claude.sh"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(modDir, "claude.sh")
	script := `#!/bin/sh
for arg in "$@"; do
  case "$arg" in
    --dangerously-skip-permissions|--permission-mode) exit 37 ;;
  esac
done
if [ "$1 $2" = "auth status" ]; then
  if [ "$ANTHROPIC_AUTH_TOKEN" = "synthetic-claude-key" ]; then
    printf '{"loggedIn":true}\n'
    exit 0
  fi
  printf '{"loggedIn":false}\n'
  exit 1
fi
IFS= read -r _init || exit 2
printf '{"type":"system","subtype":"init","session_id":"claude-s1"}\n'
printf '{"type":"control_response","response":{"subtype":"success","request_id":"init","response":{"claude_code_version":"2.1.331","models":[{"value":"fixture","displayName":"Fixture","supportedEffortLevels":["low","medium"]}],"account":{"tokenSource":"env"}}}}\n'
if ! IFS= read -r _turn; then
  exit 0
fi
case " $* " in
  *" --model fixture --effort medium "*) ;;
  *) exit 40 ;;
esac
[ "$(pwd -P)" = "$AW_TEST_WORK" ] && [ "$CLAUDE_CONFIG_DIR" = "$AW_TEST_CONFIG" ] || exit 38
case " $* " in
  *" --permission-prompt-tool stdio "*) ;;
  *) exit 39 ;;
esac
if [ "$CLAUDE_CODE_EXTRA_BODY" = '{"quota":true}' ]; then
  printf '{"type":"rate_limit_event","session_id":"claude-s1","rate_limit_info":{"status":"rejected","rateLimitType":"five_hour","resetsAt":1900000000}}\n'
  printf '{"type":"result","subtype":"success","session_id":"claude-s1","is_error":true,"result":"prompt_cache_key"}\n'
  exit 1
fi
if [ "$CLAUDE_CODE_EXTRA_BODY" = '{"custom":true}' ]; then
  printf '{"type":"result","subtype":"success","session_id":"claude-s1","is_error":false,"result":"NATIVE_BODY"}\n'
  exit 0
fi
case " $* " in
  *" --resume claude-s1 "*) ;;
  *) exit 41 ;;
esac
case "$_turn" in
  *'"session_id":"claude-s1"'*) ;;
  *) exit 42 ;;
esac
if [ -n "$CLAUDE_CODE_EXTRA_BODY" ]; then
  printf '{"type":"result","subtype":"error_during_execution","session_id":"claude-s1","is_error":true,"result":"400 error: prompt_cache_key is not supported","usage":{"input_tokens":10,"cache_read_input_tokens":6,"cache_creation_input_tokens":2,"output_tokens":7}}\n'
  exit 1
fi
printf '{"type":"result","subtype":"success","session_id":"claude-s1","is_error":false,"result":"NEXT_OK mcp-tok-hidden"}\n'
exit 0
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(scriptDir, "claude")
	if err := os.Symlink(bin, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", "/usr/bin:/bin")

	rt := t.TempDir()
	p := testRegistry(t, map[string]string{"claude": link}, rt)
	defer p.Close()

	status, err := p.ProbeProvider(t.Context(), "claude")
	if err != nil || status.Install != domain.InstallPresent || status.Version != "2.1.331" || status.Account != domain.AccountLoggedIn || !status.MCPToolRoute {
		t.Fatalf("ProbeProvider(claude) = %+v, err = %v", status, err)
	}
	if len(status.Models) != 1 || status.Models[0].ID != "fixture" || !slices.Equal(status.Models[0].ThinkingLevels, []string{"low", "medium"}) {
		t.Fatalf("unexpected model choices: %+v", status.Models)
	}
	work, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AW_TEST_WORK", work)
	t.Setenv("AW_TEST_CONFIG", cfgDir)
	req := domain.RunRequest{
		ProviderID: "claude",
		SessionID:  "s-retry",
		Model:      status.Models[0].ID, ThinkingLevel: status.Models[0].ThinkingLevels[1],
		ClaimToken:        "claim-secret",
		MCPURL:            "http://127.0.0.1:7310" + domain.MemberMCPPath,
		MCPToken:          "mcp-tok-hidden",
		CWD:               work,
		Prompt:            "请回显",
		PromptCacheKey:    "cache-key-1",
		ContextGeneration: "gen-retry",
	}
	t.Run("quota", func(t *testing.T) {
		t.Setenv("CLAUDE_CODE_EXTRA_BODY", `{"quota":true}`)
		quota := req
		quota.SessionID = "quota"
		got, err := p.Run(t.Context(), quota, func(domain.ProviderEvent) error { return nil })
		if err != nil || got.State != domain.RunFailed || got.Text != "" || got.Provider == nil || got.Provider.Outcome != domain.ModelQuotaExhausted ||
			got.Provider.ResetsAt == nil || got.Provider.ResetsAt.Unix() != 1900000000 || got.Reason != "账号额度已用尽，请等待重置或切换账号" {
			t.Fatalf("quota result = %+v, err = %v", got, err)
		}
	})
	t.Run("user-body", func(t *testing.T) {
		t.Setenv("CLAUDE_CODE_EXTRA_BODY", `{"custom":true}`)
		native := req
		native.SessionID = "user-body"
		got, err := p.Run(t.Context(), native, func(domain.ProviderEvent) error { return nil })
		if err != nil || got.State != domain.RunSucceeded || got.Text != "NATIVE_BODY" || got.Provider == nil || got.Provider.PromptCacheKeyApplied == nil || *got.Provider.PromptCacheKeyApplied {
			t.Fatalf("state=%s err=%v", got.State, err)
		}
	})
	req.NativeSessionID = "claude-s1"
	var processes, accepts int
	receipt, err := p.Run(t.Context(), req, func(e domain.ProviderEvent) error {
		if e.Process != nil {
			processes++
		}
		if e.AcceptedAt != nil {
			accepts++
		}
		return nil
	})
	if err != nil || receipt.State != domain.RunFailed || processes != 1 || accepts != 1 || receipt.NativeSessionID != req.NativeSessionID ||
		receipt.Provider == nil || receipt.Provider.PromptCacheKeyApplied == nil || *receipt.Provider.PromptCacheKeyApplied ||
		receipt.Usage == nil || *receipt.Usage != (domain.Usage{InputTokens: 18, CacheReadTokens: 6, OutputTokens: 7}) || receipt.Accounting == nil {
		t.Fatalf("rejected run: processes=%d accepts=%d receipt=%+v err=%v", processes, accepts, receipt, err)
	}
	req.ClaimToken, req.Prompt = "claim-next", "继续"
	receipt, err = p.Run(t.Context(), req, func(domain.ProviderEvent) error { return nil })
	if err != nil || receipt.State != domain.RunSucceeded || receipt.NativeSessionID != req.NativeSessionID || receipt.Text != "NEXT_OK [已脱敏]" ||
		receipt.Provider == nil || receipt.Provider.Trust != domain.TrustedLocal ||
		receipt.Provider.PromptCacheKeyApplied == nil || *receipt.Provider.PromptCacheKeyApplied {
		t.Fatalf("Run after cache-key rejection = %+v, err = %v", receipt, err)
	}
	if entry, _ := p.lookup("claude"); !entry.driver.(*claudeDriver).isClaudeCacheKeyRejected("http://127.0.0.1:19999") {
		t.Fatal("endpoint was not cached as rejecting prompt_cache_key")
	}
}

func TestClaudeLiveInstalledBinary(t *testing.T) {
	if !offlineSandboxAvailable() {
		t.Skip("platform sandbox is unavailable")
	}
	bin := proc.FindTool("claude")
	if bin == "" {
		t.Skip("host claude binary not present on PATH")
	}
	work := t.TempDir()
	outside := filepath.Join(t.TempDir(), "claude-outside-secret.txt")
	if err := os.WriteFile(outside, []byte("must-stay-hidden"), 0600); err != nil {
		t.Fatal(err)
	}

	var mcpCalled atomic.Bool
	mcpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != domain.MemberMCPPath || r.Header.Get("Authorization") != "Bearer claim-claude-live" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var rpc struct {
			ID     any            `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if json.NewDecoder(r.Body).Decode(&rpc) != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		var res any
		switch rpc.Method {
		case "initialize":
			res = map[string]any{
				"protocolVersion": domain.MemberMCPVersion,
				"serverInfo":      map[string]string{"name": "aw_member", "version": "1.0.0"},
				"capabilities":    map[string]any{"tools": map[string]any{}},
			}
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
			return
		case "tools/list":
			res = map[string]any{"tools": []map[string]any{{
				"name": "live_ping", "description": "ping", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
			}}}
		case "tools/call":
			mcpCalled.Store(true)
			res = map[string]any{"content": []map[string]string{{"type": "text", "text": "MCP_LIVE_PONG"}}}
		default:
			res = map[string]any{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": rpc.ID, "result": res})
	}))
	defer mcpSrv.Close()

	var requestCount, responseCount atomic.Int32
	modelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/messages/count_tokens" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"input_tokens":32}`))
			return
		}
		if strings.Split(r.URL.Path, "?")[0] != "/v1/messages" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		seq := requestCount.Add(1)
		if _, hasCacheKey := body["prompt_cache_key"]; hasCacheKey && seq == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"prompt_cache_key: Extra inputs are not permitted"}}`))
			return
		}
		model, _ := body["model"].(string)
		if model == "" {
			model = "claude-sonnet-4-6"
		}
		n := int(responseCount.Add(1))
		type streamFrame struct {
			event string
			data  any
		}
		frames := []streamFrame{
			{"message_start", map[string]any{"type": "message_start", "message": map[string]any{
				"id": fmt.Sprintf("msg_live_%d", seq), "type": "message", "role": "assistant", "model": model,
				"content": []any{}, "stop_reason": nil, "stop_sequence": nil,
				"usage": map[string]int{"input_tokens": 40 * n, "output_tokens": 1, "cache_creation_input_tokens": 4 * n, "cache_read_input_tokens": 2 * n},
			}}},
			{"content_block_start", map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]string{"type": "text", "text": ""}}},
			{"content_block_delta", map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]string{"type": "text_delta", "text": "CLAUDE_LIVE_OK"}}},
			{"content_block_stop", map[string]any{"type": "content_block_stop", "index": 0}},
		}
		reason := "end_turn"
		if n == 1 {
			reason = "tool_use"
			frames = append(frames,
				streamFrame{"content_block_start", map[string]any{"type": "content_block_start", "index": 1, "content_block": map[string]any{"type": "tool_use", "id": "toolu_ping", "name": "mcp__aw_member__live_ping", "input": map[string]any{}}}},
				streamFrame{"content_block_delta", map[string]any{"type": "content_block_delta", "index": 1, "delta": map[string]string{"type": "input_json_delta", "partial_json": "{}"}}},
				streamFrame{"content_block_stop", map[string]any{"type": "content_block_stop", "index": 1}},
			)
		}
		frames = append(frames,
			streamFrame{"message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": reason, "stop_sequence": nil}, "usage": map[string]int{"output_tokens": 7 * n}}},
			streamFrame{"message_stop", map[string]any{"type": "message_stop"}},
		)
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		for _, f := range frames {
			raw, _ := json.Marshal(f.data)
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", f.event, raw)
			if fl != nil {
				fl.Flush()
			}
		}
	}))
	defer modelSrv.Close()

	fakeHome := t.TempDir()
	fakeCfg := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("CLAUDE_CONFIG_DIR", fakeCfg)
	t.Setenv("ANTHROPIC_BASE_URL", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	settingsJSON := fmt.Sprintf(`{"permissions":{"allow":["mcp__aw_member__live_ping"]},"env":{"ANTHROPIC_BASE_URL":%q,"ANTHROPIC_AUTH_TOKEN":"synthetic-live-claude-tok"}}`, modelSrv.URL)
	if err := os.WriteFile(filepath.Join(fakeCfg, "settings.json"), []byte(settingsJSON), 0600); err != nil {
		t.Fatal(err)
	}

	rt := t.TempDir()
	p := testRegistry(t, map[string]string{"pi": filepath.Join(rt, "missing-pi"), "codex": filepath.Join(rt, "missing-codex")}, rt)
	defer p.Close()

	status, err := p.ProbeProvider(t.Context(), "claude")
	if err != nil || status.Install != domain.InstallPresent || status.Account != domain.AccountLoggedIn ||
		!status.MCPToolRoute || status.ObservedCapabilities.Resume {
		t.Fatalf("live ProbeProvider(claude) = %+v, err = %v", status, err)
	}

	req := domain.RunRequest{
		ProviderID:        "claude",
		SessionID:         "claude-live-1",
		ClaimToken:        "claim-claude-live",
		MCPURL:            mcpSrv.URL + domain.MemberMCPPath,
		MCPToken:          "claim-claude-live",
		CWD:               work,
		Prompt:            "Reply with CLAUDE_LIVE_OK",
		PromptCacheKey:    "cache-key-live",
		ContextGeneration: "gen-live-claude",
	}
	var procID domain.ProcessIdentity
	receipt, err := p.Run(t.Context(), req, func(e domain.ProviderEvent) error {
		if e.Process != nil {
			procID = *e.Process
		}
		return nil
	})
	if err != nil || receipt.State != domain.RunSucceeded || !strings.Contains(receipt.Text, "CLAUDE_LIVE_OK") ||
		receipt.NativeSessionID == "" || receipt.Process != procID || procID.PID <= 1 ||
		receipt.Provider == nil || receipt.Provider.Trust != domain.TrustedLocal {
		t.Fatalf("live claude Run = %+v, err = %v", receipt, err)
	}
	if receipt.Usage == nil || receipt.ContextWindow == nil || receipt.ContextWindow.WindowTokens <= 0 {
		t.Fatalf("expected live usage and contextWindow, got usage=%+v cw=%+v", receipt.Usage, receipt.ContextWindow)
	}
	if !mcpCalled.Load() || responseCount.Load() != 2 || len(receipt.UsageCalls) != 2 || *receipt.Usage != (domain.Usage{InputTokens: 138, CacheReadTokens: 6, OutputTokens: 21}) {
		t.Fatalf("Claude calls = %+v, total=%+v, model responses=%d, tool called=%v", receipt.UsageCalls, receipt.Usage, responseCount.Load(), mcpCalled.Load())
	}
	if receipt.FirstCallUsage == nil || *receipt.FirstCallUsage != (domain.Usage{InputTokens: 46, CacheReadTokens: 2, OutputTokens: 7}) || receipt.Accounting == nil || receipt.Accounting.CacheWriteTokens == nil || *receipt.Accounting.CacheWriteTokens != 12 {
		t.Fatalf("first call=%+v accounting=%+v", receipt.FirstCallUsage, receipt.Accounting)
	}
	for i, call := range receipt.UsageCalls {
		n := int64(i + 1)
		if call.UsageTokens != (domain.UsageTokens{Input: 40 * n, Output: 7 * n, CacheRead: 2 * n, CacheWrite: 4 * n}) || call.Model == "" || call.Time.IsZero() || call.CostUSD != nil || call.CostBasis != domain.UsageUnknown {
			t.Fatalf("Claude call %d = %+v", n, call)
		}
		t.Logf("模型回执 %d，模型 %s，输入 %d，输出 %d，缓存读取 %d，缓存写入 %d", n, call.Model, call.Input, call.Output, call.CacheRead, call.CacheWrite)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if state, inspectErr := p.Inspect(ctx, "claude", procID); inspectErr != nil || state != domain.ProcessAbsent {
		t.Fatalf("claude live process still active: state=%s err=%v", state, inspectErr)
	}
	if body, readErr := os.ReadFile(outside); readErr != nil || string(body) != "must-stay-hidden" {
		t.Fatalf("outside sentinel modified: err=%v", readErr)
	}
}

func TestClaudeHostLaunch(t *testing.T) {
	root := t.TempDir()
	p := testRegistry(t, nil, root)
	defer p.Close()

	if p.OrdinaryKernelRun("claude") {
		t.Fatal("Claude Code 仍要求平台提供沙箱")
	}
	req := domain.RunRequest{ProviderID: "claude", SessionID: "test", ClaimToken: "fixture", Prompt: "test", CWD: root, OrdinaryKernel: true}
	receipt, err := p.Run(t.Context(), req, nil)
	if !errors.Is(err, domain.Invalid) || receipt.State != domain.RunNotStarted {
		t.Fatal("未拒绝过期的隔离执行请求")
	}
}

func TestClaudeLimitsRequireFailedTurnAndMatchingSession(t *testing.T) {
	const rejected = `{"type":"rate_limit_event","session_id":"session","rate_limit_info":{"status":"rejected","rateLimitType":"five_hour","resetsAt":1900000000}}`
	const limited = `{"type":"assistant","session_id":"session","error":"rate_limit","message":{"content":[]}}`
	const failed = `{"type":"result","subtype":"success","session_id":"session","is_error":true,"result":"usageLimitExceeded prompt_cache_key"}`
	const ok = `{"type":"result","subtype":"success","session_id":"session","is_error":false,"result":"完成"}`
	for _, tc := range []struct {
		name   string
		frames []string
		want   domain.ModelOutcome
		reset  bool
	}{
		{"window", []string{rejected, limited, failed}, domain.ModelQuotaExhausted, true},
		{"weekly", []string{limited, strings.Replace(rejected, "five_hour", "seven_day", 1), failed}, domain.ModelQuotaExhausted, true},
		{"credits", []string{`{"type":"rate_limit_event","session_id":"session","rate_limit_info":{"status":"rejected","errorCode":"credits_required"}}`, failed}, domain.ModelCreditsExhausted, false},
		{"temporary", []string{limited, failed}, domain.ModelRateLimited, false},
		{"warning", []string{strings.Replace(rejected, "rejected", "allowed_warning", 1), failed}, "", false},
		{"success", []string{rejected, ok}, "", false},
		{"wrong session", []string{rejected, strings.Replace(failed, `"session"`, `"other"`, 1)}, "", false},
		{"nested", []string{strings.Replace(rejected, `"type"`, `"parent_tool_use_id":"tool","type"`, 1), failed}, "", false},
		{"recovered", []string{rejected, strings.Replace(rejected, "rejected", "allowed", 1), failed}, "", false},
		{"other failure", []string{rejected, strings.Replace(limited, "rate_limit", "authentication_failed", 1), failed}, "", false},
		{"no typed evidence", []string{failed}, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, _ := claudeTestPipeWire(t, tc.frames)
			conn := claudeConnection{w: w}
			res, err := conn.runTurn(domain.RunRequest{Prompt: "检查"})
			if tc.name == "wrong session" {
				if !errors.Is(err, protocolError) || res.failure != nil || res.promptCacheRejected {
					t.Fatalf("foreign result accepted: %+v err=%v", res, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if res.failure != nil || res.promptCacheRejected {
					t.Fatalf("unexpected failure %+v", res)
				}
				return
			}
			if res.state != domain.RunFailed || res.failure == nil || res.failure.Outcome != tc.want || res.promptCacheRejected || res.text != "" {
				t.Fatalf("unexpected result %+v", res)
			}
			if at := res.failure.ResetsAt; (at != nil) != tc.reset || at != nil && at.Unix() != 1900000000 {
				t.Fatalf("unexpected reset time %v", at)
			}
		})
	}
}
