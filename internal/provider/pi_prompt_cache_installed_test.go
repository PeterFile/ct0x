package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

const piPromptCacheFixtureProvider = "aw-cache-fixture"
const piPromptCacheFixtureReply = "synthetic cache fixture reply"

type piPromptCacheFixtureRequest struct {
	Model    string          `json:"model"`
	Key      json.RawMessage `json:"prompt_cache_key"`
	Messages json.RawMessage `json:"messages"`
}

func TestPiInstalledPromptCache(t *testing.T) {
	if os.Getenv("AW_TEST_PI_PROMPT_CACHE") != "1" {
		t.Skip("set AW_TEST_PI_PROMPT_CACHE=1 to test the installed Pi with a loopback model")
	}
	executable := os.Getenv("AW_TEST_NATIVE_PI_BINARY")
	if executable == "" {
		var err error
		executable, err = exec.LookPath("pi")
		if err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()
	home := filepath.Join(root, "home")
	profile := filepath.Join(home, "pi")
	if err := os.MkdirAll(profile, 0700); err != nil {
		t.Fatal(err)
	}
	const apiKey = "synthetic-pi-cache-api-key"
	requests := make(chan piPromptCacheFixtureRequest, 16)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.RequestURI == "/v1/models" && r.Header.Get("Authorization") == "" {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"object":"list","data":[{"id":"cache-enabled"},{"id":"cache-disabled"}]}`)
			return
		}
		if r.URL.Path == domain.MemberMCPPath {
			if r.Method != http.MethodPost {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer synthetic-pi-cache-claim-") {
				http.Error(w, "invalid synthetic MCP binding", http.StatusUnauthorized)
				return
			}
			writePiPromptCacheFixtureMCP(w, r)
			return
		}
		if r.RequestURI != "/v1/chat/completions" || r.Method != http.MethodPost ||
			r.Header.Get("Authorization") != "Bearer "+apiKey {
			t.Errorf("Pi attempted an unexpected synthetic request: method=%q path=%q authenticated=%t",
				r.Method, r.URL.Path, r.Header.Get("Authorization") == "Bearer "+apiKey)
			http.Error(w, "unexpected synthetic model request", http.StatusForbidden)
			return
		}
		var request piPromptCacheFixtureRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&request); err != nil {
			t.Errorf("invalid synthetic model request: %v", err)
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		select {
		case requests <- request:
		default:
			t.Error("Pi made too many synthetic model requests")
			http.Error(w, "too many requests", http.StatusBadRequest)
			return
		}
		writePiPromptCacheFixtureReply(w, request.Model)
	}))
	defer server.Close()
	mcp := httptest.NewServer(server.Config.Handler)
	defer mcp.Close()

	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
		t.Setenv(name, server.URL)
	}
	t.Setenv("NO_PROXY", "127.0.0.1,localhost")
	t.Setenv("no_proxy", "127.0.0.1,localhost")
	t.Setenv("HOME", home)
	t.Setenv("PI_CODING_AGENT_DIR", profile)
	t.Setenv("DO_NOT_TRACK", "1")
	t.Setenv("AW_PI_CACHE_FIXTURE_API_KEY", apiKey)

	type fixtureModel struct {
		ID            string            `json:"id"`
		ContextWindow int               `json:"contextWindow"`
		MaxTokens     int               `json:"maxTokens"`
		Compat        map[string]string `json:"compat"`
	}
	models := []fixtureModel{
		{"cache-enabled", 16000, 2000, map[string]string{"promptCacheKeyMode": "enabled"}},
		{"cache-disabled", 16000, 2000, map[string]string{"promptCacheKeyMode": "disabled"}},
	}
	settings := map[string]any{
		"defaultProvider": piPromptCacheFixtureProvider, "defaultModel": models[0].ID,
		"transport": "sse", "retry": map[string]bool{"enabled": false},
	}
	catalog := map[string]any{"providers": map[string]any{piPromptCacheFixtureProvider: map[string]any{
		"baseUrl": server.URL + "/v1", "api": "openai-completions",
		"apiKey": "$AW_PI_CACHE_FIXTURE_API_KEY", "models": models,
	}}}
	for name, value := range map[string]any{"settings.json": settings, "models.json": catalog} {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(profile, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}

	p := testRegistry(t, map[string]string{"pi": executable}, filepath.Join(root, "runtime"))
	p.ConfigureConnection("pi", domain.ConnectionModel{Provider: piPromptCacheFixtureProvider, Model: models[0].ID})
	defer func() {
		if err := p.Close(); err != nil {
			t.Error(err)
		}
	}()
	probeCtx, cancelProbe := context.WithTimeout(t.Context(), 30*time.Second)
	status, err := p.ProbeProvider(probeCtx, "pi")
	cancelProbe()
	if err != nil || status.Version != "1.5.2" || status.Account != domain.AccountLoggedIn || status.Connection.ResolvedModel.Provider != piPromptCacheFixtureProvider {
		t.Fatalf("Pi synthetic binding unavailable: version=%q account=%q evidence=%q err=%v", status.Version, status.Account, status.Evidence, err)
	}
	cases := []struct {
		name, model, serviceKey string
		turns                   int
	}{
		{"first", "cache-enabled", "fixture-server-key-first", 2},
		{"second", "cache-enabled", "fixture-server-key-second", 2},
		{"cold-resume", "cache-enabled", "fixture-server-key-cold-resume", 2},
		{"disabled", "cache-disabled", "fixture-server-key-disabled", 1},
		{"unkeyed", "cache-enabled", "", 1},
	}
	seen := make(map[string]bool)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
			defer cancel()
			req := domain.RunRequest{
				ProviderID: "pi", Model: piPromptCacheFixtureProvider + "/" + tc.model,
				SessionID: domain.ID(tc.name), PromptCacheKey: tc.serviceKey, CWD: root,
				MCPURL: mcp.URL + domain.MemberMCPPath, Trust: domain.TrustedLocal,
				SingleUse: tc.name == "cold-resume",
			}
			var process domain.ProcessIdentity
			for turn := 0; turn < tc.turns; turn++ {
				req.ClaimToken = fmt.Sprintf("synthetic-pi-cache-claim-%s-%d", tc.name, turn)
				req.MCPToken = req.ClaimToken
				req.Prompt = fmt.Sprintf("Reply to synthetic turn %d. The prompt is irrelevant to model cache routing.", turn+1)
				r, err := p.Run(ctx, req, func(domain.ProviderEvent) error { return nil })
				if err != nil || r.State != domain.RunSucceeded || r.Provider == nil ||
					r.NativeSessionID == "" || r.Text != piPromptCacheFixtureReply {
					t.Fatalf("turn %d failed: state=%s reason=%q err=%v", turn+1, r.State, r.Reason, err)
				}
				if turn == 0 {
					if seen[r.NativeSessionID] {
						t.Fatal("distinct workspace sessions shared one Pi session")
					}
					seen[r.NativeSessionID] = true
					process = r.Process
				} else {
					if r.NativeSessionID != req.NativeSessionID {
						t.Fatal("continuation did not resume the original Pi session")
					}
					reused := r.Process == process
					if reused == req.SingleUse {
						t.Fatalf("continuation reused process=%t with single use=%t", reused, req.SingleUse)
					}
					t.Logf("continuation resumed native session %s, reused Pi process=%t", r.NativeSessionID, reused)
				}
				req.NativeSessionID = r.NativeSessionID

				var observed piPromptCacheFixtureRequest
				select {
				case observed = <-requests:
				default:
					t.Fatal("Pi completed without a real HTTP model request")
				}
				if turn > 0 && (!strings.Contains(string(observed.Messages), "Reply to synthetic turn 1.") ||
					!strings.Contains(string(observed.Messages), "Reply to synthetic turn 2.")) {
					t.Fatal("the continuation HTTP input did not include its original and new prompts")
				}
				if observed.Model != tc.model {
					t.Fatalf("HTTP model = %q, want %q", observed.Model, tc.model)
				}
				receipt := r.Provider.PromptCacheKeyApplied
				if tc.model == "cache-disabled" {
					if len(observed.Key) != 0 || receipt == nil || *receipt {
						t.Fatal("Pi reported or sent a cache key for the disabled model")
					}
					continue
				}
				want := tc.serviceKey
				if want == "" {
					want = r.NativeSessionID
					if receipt != nil {
						t.Fatal("an unkeyed request reported an applied service cache key")
					}
				} else if receipt == nil || !*receipt {
					t.Fatal("the current run lacks evidence of the applied service cache key")
				}
				var key string
				if json.Unmarshal(observed.Key, &key) != nil || key != want {
					t.Fatalf("turn %d carried an unexpected HTTP cache key", turn+1)
				}
			}
		})
	}
	if len(requests) != 0 {
		t.Fatal("Pi made additional synthetic model requests")
	}
}

func writePiPromptCacheFixtureMCP(w http.ResponseWriter, r *http.Request) {
	var request struct {
		ID     json.RawMessage
		Method string
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&request); err != nil {
		http.Error(w, "invalid synthetic MCP request", http.StatusBadRequest)
		return
	}
	if len(request.ID) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	result := map[string]any{}
	switch request.Method {
	case "initialize":
		result = map[string]any{"protocolVersion": domain.MemberMCPVersion,
			"serverInfo":   map[string]string{"name": "cache-fixture", "version": "1.0.0"},
			"capabilities": map[string]any{"tools": map[string]any{}}}
	case "tools/list":
		result["tools"] = []any{map[string]any{"name": "list_members", "description": "synthetic member catalog",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}}}
	case "ping":
	default:
		http.Error(w, "unexpected synthetic MCP method", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
}

func writePiPromptCacheFixtureReply(w http.ResponseWriter, model string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, choice := range []map[string]any{
		{"index": 0, "delta": map[string]any{"role": "assistant", "content": piPromptCacheFixtureReply}, "finish_reason": nil},
		{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"},
	} {
		data, _ := json.Marshal(map[string]any{"id": "synthetic-cache-response", "object": "chat.completion.chunk",
			"created": 1, "model": model, "choices": []any{choice}})
		_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
	}
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
}
