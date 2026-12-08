//go:build darwin && cgo

package provider

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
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

func TestOpenCodeDarwin4TupleOwnership(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			accepted <- conn
		}
	}()

	client, err := net.DialTimeout("tcp4", ln.Addr().String(), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	srvConn := <-accepted
	defer srvConn.Close()

	laddr := client.LocalAddr().(*net.TCPAddr)
	raddr := client.RemoteAddr().(*net.TCPAddr)
	matched, err := tcp4TupleBelongsToPID(os.Getpid(), laddr, raddr)
	if err != nil || !matched {
		t.Fatalf("self PID 4-tuple check failed: matched=%t err=%v", matched, err)
	}
	wrongMatched, _ := tcp4TupleBelongsToPID(1, laddr, raddr)
	if wrongMatched {
		t.Fatal("unrelated PID 1 falsely matched self listener 4-tuple")
	}
}

func TestOpenCodeLiveInstalledBinaryInSandbox(t *testing.T) {
	if !offlineSandboxAvailable() {
		t.Skip("macOS Seatbelt unavailable")
	}
	if bin := proc.FindTool("opencode"); bin == "" {
		t.Skip("host opencode binary not present on PATH")
	}

	var mcpCalled atomic.Bool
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
			res = map[string]any{"protocolVersion": domain.MemberMCPVersion, "serverInfo": map[string]string{"name": "aw_member", "version": "1.0.0"}, "capabilities": map[string]any{"tools": map[string]any{}}}
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
			return
		case "tools/list":
			res = map[string]any{"tools": []map[string]any{{"name": "oc_check", "description": "check", "inputSchema": map[string]any{"type": "object"}}}}
		case "tools/call":
			mcpCalled.Store(true)
			res = map[string]any{"content": []map[string]string{{"type": "text", "text": "OC_MCP_OK"}}}
		default:
			res = map[string]any{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": rpc.ID, "result": res})
	}))
	defer mcpSrv.Close()

	modelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Split(r.URL.Path, "?")[0] != "/v1/chat/completions" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		var body struct {
			Model string `json:"model"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		model := body.Model
		if model == "" {
			model = "fixture-chat"
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		chunks := []any{
			map[string]any{"id": "oc-1", "object": "chat.completion.chunk", "created": 1, "model": model, "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": "OPENCODE_LIVE_OK"}, "finish_reason": nil}}},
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
	dummyDB := filepath.Join(dataHome, "opencode", "opencode.db")
	dummyBytes := []byte("synthetic-host-opencode-db-untouched")
	if err := os.WriteFile(dummyDB, dummyBytes, 0600); err != nil {
		t.Fatal(err)
	}
	beforeSum := sha256.Sum256(dummyBytes)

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
	t.Setenv("XDG_DATA_HOME", dataHome)
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	for _, entry := range openCodeEnvProviderHosts {
		t.Setenv(entry.envVar, "")
	}

	rt := t.TempDir()
	p := New(filepath.Join(rt, "missing-pi"), filepath.Join(rt, "missing-codex"), rt)
	defer p.Close()

	status, err := p.ProbeProvider(t.Context(), "opencode")
	if err != nil || status.Install != domain.InstallPresent || status.Account != domain.AccountLoggedIn || !status.MCPToolRoute {
		t.Fatalf("live ProbeProvider(opencode) = %+v, err = %v", status, err)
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
		receipt.Process != procID || procID.PID <= 1 || receipt.Provider == nil || receipt.Provider.Trust != domain.ProviderSandbox {
		t.Fatalf("live opencode Run = %+v, err = %v", receipt, err)
	}
	if receipt.Usage == nil || receipt.Usage.InputTokens <= 0 || receipt.Usage.OutputTokens <= 0 {
		t.Fatalf("expected opencode usage, got %+v", receipt.Usage)
	}
	_ = mcpCalled.Load()

	afterBytes, err := os.ReadFile(dummyDB)
	if err != nil || sha256.Sum256(afterBytes) != beforeSum {
		t.Fatalf("host opencode.db modified: err=%v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if state, inspectErr := p.Inspect(ctx, procID); inspectErr != nil || state != domain.ProcessAbsent {
		t.Fatalf("opencode live process still active: state=%s err=%v", state, inspectErr)
	}
}
