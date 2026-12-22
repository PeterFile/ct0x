package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/proc"
)

func TestOpenCodeLiveInstalledACP(t *testing.T) {
	if bin := proc.FindTool("opencode"); bin == "" {
		if os.Getenv("AW_REQUIRE_OPENCODE_MANAGED_TEST") == "1" {
			t.Fatal("native OpenCode fixture is required")
		}
		t.Skip("host opencode binary not present on PATH")
	}

	var mcpInitialized atomic.Bool
	mcpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != domain.MemberMCPPath || r.Header.Get("Authorization") != "Bearer claim-oc-live" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var rpc struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		if json.NewDecoder(r.Body).Decode(&rpc) != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		var res any
		switch rpc.Method {
		case "initialize":
			mcpInitialized.Store(true)
			res = map[string]any{"protocolVersion": domain.MemberMCPVersion, "serverInfo": map[string]string{"name": "aw_member", "version": "1.0.0"}, "capabilities": map[string]any{"tools": map[string]any{}}}
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
			return
		case "tools/list":
			res = map[string]any{"tools": []map[string]any{{"name": "oc_check", "description": "check", "inputSchema": map[string]any{"type": "object"}}}}
		case "tools/call":
			res = map[string]any{"content": []map[string]string{{"type": "text", "text": "OC_MCP_OK"}}}
		default:
			res = map[string]any{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": rpc.ID, "result": res})
	}))
	defer mcpSrv.Close()

	var modelCalls atomic.Int32
	var sawMemberTool, resumed atomic.Bool
	modelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		modelCalls.Add(1)
		if strings.Split(r.URL.Path, "?")[0] != "/v1/chat/completions" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		var body struct {
			Model    string `json:"model"`
			Tools    []struct{ Function struct{ Name string } }
			Messages []struct {
				Role    string
				Content json.RawMessage
			}
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		for _, tool := range body.Tools {
			if tool.Function.Name == "aw_member_oc_check" {
				sawMemberTool.Store(true)
			}
		}
		content := "OPENCODE_LIVE_OK"
		var previous bool
		for _, message := range body.Messages {
			if message.Role == "assistant" && strings.Contains(string(message.Content), "OPENCODE_LIVE_OK") {
				previous = true
			}
			if previous && message.Role == "user" && strings.Contains(string(message.Content), "SECOND_PROMPT") {
				content = "OPENCODE_RESUMED"
				resumed.Store(true)
			}
		}
		model := body.Model
		if model == "" {
			model = "fixture-chat"
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		chunks := []any{
			map[string]any{"id": "oc-1", "object": "chat.completion.chunk", "created": 1, "model": model, "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": content}, "finish_reason": nil}}},
			map[string]any{"id": "oc-1", "object": "chat.completion.chunk", "created": 1, "model": model, "choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}}},
			map[string]any{"id": "oc-1", "object": "chat.completion.chunk", "created": 1, "model": model, "choices": []any{}, "usage": map[string]any{"prompt_tokens": 35, "completion_tokens": 5, "total_tokens": 40, "prompt_tokens_details": map[string]any{"cached_tokens": 2}}},
		}
		for _, ch := range chunks {
			raw, _ := json.Marshal(ch)
			_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		if fl != nil {
			fl.Flush()
		}
	}))
	defer modelSrv.Close()

	home := t.TempDir()
	dataHome := filepath.Join(home, "data")
	cfgHome := filepath.Join(home, "cfg")
	if err := os.MkdirAll(filepath.Join(dataHome, "opencode"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cfgHome, "opencode"), 0700); err != nil {
		t.Fatal(err)
	}
	cfgJSON := fmt.Sprintf(`{
		"model": "aw-fixture/fixture-chat",
		"autoupdate": false,
		"share": "disabled",
		"providers": {
			"aw-fixture": {
				"name": "AW synthetic",
				"package": "@opencode/ai/providers/openai-compatible",
				"settings": {
					"apiKey": "synthetic-oc-api-key",
					"baseURL": %q,
					"timeout": 5000
				},
				"models": {
					"fixture-chat": {
						"name": "fixture-chat",
						"limit": {"context": 16000, "output": 2000},
						"capabilities": {"toolCall": true}
					}
				}
			}
		}
	}`, modelSrv.URL+"/v1")
	if err := os.WriteFile(filepath.Join(cfgHome, "opencode", "opencode.json"), []byte(cfgJSON), 0600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", home)
	t.Setenv("OPENCODE_CONFIG", "")
	t.Setenv("OPENCODE_CONFIG_CONTENT", "")
	t.Setenv("XDG_DATA_HOME", dataHome)
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	for _, key := range []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "OPENROUTER_API_KEY", "DEEPSEEK_API_KEY", "GOOGLE_GENERATIVE_AI_API_KEY", "GEMINI_API_KEY"} {
		t.Setenv(key, "")
	}

	rt := t.TempDir()
	p := testRegistry(t, map[string]string{"pi": filepath.Join(rt, "missing-pi"), "codex": filepath.Join(rt, "missing-codex")}, rt)
	defer p.Close()

	status, err := p.ProbeProvider(t.Context(), "opencode")
	if err != nil || status.Install != domain.InstallPresent || status.Account != domain.AccountNotRequired || !status.MCPToolRoute || status.ObservedCapabilities.Resume {
		t.Fatalf("live ProbeProvider(opencode) = %+v, err = %v", status, err)
	}

	if n := modelCalls.Load(); n != 0 {
		t.Fatalf("discovery made %d model requests", n)
	}

	work := t.TempDir()
	req := domain.RunRequest{
		ProviderID:        "opencode",
		SessionID:         "oc-live-1",
		ClaimToken:        "claim-oc-live",
		MCPURL:            mcpSrv.URL + domain.MemberMCPPath,
		MCPToken:          "claim-oc-live",
		CWD:               work,
		Prompt:            "Reply with OPENCODE_LIVE_OK",
		ContextGeneration: "gen-oc-live",
	}
	var procID domain.ProcessIdentity
	receipt, err := p.Run(t.Context(), req, func(e domain.ProviderEvent) error {
		if e.Process != nil {
			procID = *e.Process
		}
		return nil
	})
	if err != nil || receipt.State != domain.RunSucceeded || !strings.Contains(receipt.Text, "OPENCODE_LIVE_OK") ||
		receipt.Process != procID || procID.PID <= 1 || receipt.Provider == nil || receipt.Provider.Trust != domain.TrustedLocal {
		t.Fatalf("live opencode Run = %+v, err = %v", receipt, err)
	}
	if receipt.Usage == nil || *receipt.Usage != (domain.Usage{InputTokens: 35, CacheReadTokens: 2, OutputTokens: 5}) {
		t.Fatalf("synthetic OpenCode usage = %+v", receipt.Usage)
	}
	if len(receipt.UsageCalls) != 0 || receipt.Accounting == nil {
		t.Fatalf("ACP aggregate = %+v, calls = %+v", receipt.Accounting, receipt.UsageCalls)
	}
	if n := modelCalls.Load(); n == 0 {
		t.Fatal("run did not reach the synthetic model")
	}
	if !mcpInitialized.Load() {
		t.Fatal("managed run did not initialize its assigned MCP route")
	}

	if supported(status.Version, [3]int{2, 5, 1}) && !sawMemberTool.Load() {
		t.Fatal("OpenCode 已初始化，但模型首轮未收到成员工具")
	}
	if receipt.NativeSessionID == "" || !status.Capabilities.Resume {
		t.Fatal("OpenCode 未返回可续接的会话")
	}
	req.NativeSessionID, req.Prompt = receipt.NativeSessionID, "SECOND_PROMPT"
	req.ContextGeneration = "gen-oc-second"
	next, err := p.Run(t.Context(), req, func(domain.ProviderEvent) error { return nil })
	if err != nil || next.State != domain.RunSucceeded || next.NativeSessionID != req.NativeSessionID ||
		!resumed.Load() || !strings.Contains(next.Text, "OPENCODE_RESUMED") || strings.Contains(next.Text, "OPENCODE_LIVE_OK") {
		t.Fatalf("OpenCode 续接未命中原会话或混入了历史输出，状态 %s，错误 %v", next.State, err)
	}
	if files, err := filepath.Glob(filepath.Join(rt, "opencode-*", "members.json")); err != nil || len(files) > 0 {
		t.Fatal("本轮临时成员凭据未清理")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if state, inspectErr := p.Inspect(ctx, "opencode", procID); inspectErr != nil || state != domain.ProcessAbsent {
		t.Fatalf("opencode live process still active: state=%s err=%v", state, inspectErr)
	}
}

func TestManagedOpenCodeUsesNativeACP(t *testing.T) {
	root := t.TempDir()
	registry, err := NewProductionRegistry(nil, root, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = registry.Close() })
	if spec, ok := registry.Spec("opencode"); !ok || spec.Transport != string(TransportACP) || registry.OrdinaryKernelRun("opencode") {
		t.Fatal("内置 OpenCode 应直接运行原生 ACP")
	}
}
