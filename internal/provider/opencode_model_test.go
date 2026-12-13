package provider

import (
	"bufio"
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
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestOpenCodeLocalModelBroker(t *testing.T) {
	var approved, other atomic.Int32
	unexpected := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		other.Add(1)
	}))
	defer unexpected.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		approved.Add(1)
		if r.URL.RequestURI() != openCodeModelRoute || r.Method != http.MethodPost || r.Header.Get("Authorization") != "" ||
			r.Header.Get("X-Host-Credential") != "" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected upstream request metadata")
		}
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		if strings.Contains(string(b), `"redirect"`) {
			http.Redirect(w, r, unexpected.URL, http.StatusTemporaryRedirect)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: synthetic fragment\n\n")
		w.(http.Flusher).Flush()
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	model, err := parseOpenCodeLocalModel(upstream.URL, "scoped-model")
	if err != nil {
		t.Fatal(err)
	}
	var delivered atomic.Bool
	broker, transport := model.broker("per-run-fixture", &delivered)
	defer transport.CloseIdleConnections()
	for _, test := range []struct {
		method, path, data, auth string
		want                     int
	}{
		{http.MethodGet, openCodeModelRoute, `{}`, "", http.StatusMethodNotAllowed},
		{http.MethodPost, "/different-model-endpoint", `{}`, "per-run-fixture", http.StatusForbidden},
		{http.MethodPost, openCodeModelRoute + "?key=external", `{}`, "per-run-fixture", http.StatusForbidden},
		{http.MethodPost, openCodeModelRoute, `{"model":"scoped-model","stream":true}`, "another-run", http.StatusForbidden},
		{http.MethodPost, openCodeModelRoute, `{"model":"another-model","stream":true}`, "per-run-fixture", http.StatusBadRequest},
		{http.MethodPost, openCodeModelRoute, `{"model":"scoped-model","model":"another-model","stream":true}`, "per-run-fixture", http.StatusBadRequest},
		{http.MethodPost, openCodeModelRoute, `{"model":"scoped-model","stream":false}`, "per-run-fixture", http.StatusBadRequest},
		{http.MethodPost, openCodeModelRoute, `{"model":"scoped-model","stream":true,"redirect":true}`, "per-run-fixture", http.StatusBadGateway},
		{http.MethodPost, openCodeModelRoute, `{"model":"scoped-model","stream":true}`, "per-run-fixture", http.StatusOK},
	} {
		req := httptest.NewRequest(test.method, test.path, strings.NewReader(test.data))
		req.Header.Set("Authorization", "Bearer "+test.auth)
		req.Header.Set("X-Host-Credential", "synthetic-host-token")
		req.Header.Set("Cookie", "private=synthetic")
		res := httptest.NewRecorder()
		broker.Handler.ServeHTTP(res, req)
		if res.Code != test.want {
			t.Errorf("%s %s with %s returned %d, want %d", test.method, test.path, test.data, res.Code, test.want)
		}
		if test.want == http.StatusOK && (res.Body.String() != "data: synthetic fragment\n\ndata: [DONE]\n\n" || !delivered.Load()) {
			t.Errorf("stream returned %q delivered=%v", res.Body.String(), delivered.Load())
		}
	}
	if approved.Load() != 2 || other.Load() != 0 {
		t.Fatalf("upstream requests=%d redirect requests=%d", approved.Load(), other.Load())
	}
}

func TestOpenCodeProductionConfig(t *testing.T) {
	dir := t.TempDir()
	entry := map[string]string{
		"id": "opencode-local", "path": filepath.Join(dir, "missing"), "transport": string(TransportACP),
		"version": "3.1.0-future", "sha256": strings.Repeat("1", 64),
		"profile": openCodeProfile, "model_endpoint": "http://127.0.0.1:8371", "model_id": "fixture-chat",
	}
	base := New("", "", dir)
	register := func() (*Registry, error) {
		data, err := json.Marshal([]map[string]string{entry})
		if err != nil {
			t.Fatal(err)
		}
		return NewProductionRegistry(base, dir, string(data))
	}
	r, err := register()
	if err != nil || r.selected[entry["id"]].production.openCode.id != "fixture-chat" {
		t.Fatalf("valid OpenCode registration: %v", err)
	}
	for _, invalid := range []struct{ key, value string }{
		{"profile", ""}, {"profile", "generic-account"}, {"version", ""}, {"version", " 3.1.0"}, {"transport", "non-interactive"},
		{"model_id", ""}, {"model_id", "external/model"}, {"model_endpoint", "http://127.0.0.1:8341/../v1"},
		{"model_endpoint", "http://user:token@127.0.0.1:8341"}, {"model_endpoint", "http://localhost.example:8341"},
		{"model_endpoint", "http://[::]:8341"}, {"model_endpoint", "http://169.254.169.254:8341"},
		{"model_endpoint", "http://127.0.0.1:0"}, {"model_endpoint", "https://127.0.0.1:8341"},
	} {
		old := entry[invalid.key]
		entry[invalid.key] = invalid.value
		if _, err := register(); err == nil {
			t.Errorf("accepted invalid registration field %s=%q", invalid.key, invalid.value)
		}
		entry[invalid.key] = old
	}
	if r.selected[entry["id"]].production.openCode.allows("another-model") {
		t.Fatal("accepted an unbound model")
	}
}

func TestOpenCodeReconciliationRetainsUnverifiedNamespace(t *testing.T) {
	dir := t.TempDir()
	base := New("", "", dir)
	r, err := NewProductionRegistry(base, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	process := domain.ProcessIdentity{PID: 2, PGID: 2, StartedAt: "synthetic", BootID: "test"}
	if err := writeSandboxProcessMarker(dir, "opencode", sandboxProcessRecord{Process: process}); err != nil {
		t.Fatal(err)
	}
	if got, err := r.inspectSandboxProcess(t.Context(), process, "opencode"); got != domain.ProcessAbsent || err != nil {
		t.Fatalf("restart before model permit = %s, %v", got, err)
	}
	if err := writeSandboxProcessMarker(dir, "opencode", sandboxProcessRecord{Process: process, Worker: &domain.NativeWorkerIdentity{}}); err != nil {
		t.Fatal(err)
	}
	if got, err := r.inspectSandboxProcess(t.Context(), process, "opencode"); got == domain.ProcessAbsent {
		t.Fatalf("restart released an unverified namespace: %s, %v", got, err)
	}
}

func TestOpenCodeACPExpectedVersionHandshake(t *testing.T) {
	ctx := context.Background()
	modelID := openCodeModelPrefix + "fixture-chat"
	for _, tc := range []struct {
		name            string
		reportedVersion string
		expectedVersion string
		wantState       domain.RunState
	}{
		{name: "matches registered future version", reportedVersion: "3.1.0-future", expectedVersion: "3.1.0-future", wantState: domain.RunSucceeded},
		{name: "rejects mismatched version", reportedVersion: "3.1.0-future", expectedVersion: "3.2.0-future", wantState: domain.RunNotStarted},
		{name: "rejects empty expected version", reportedVersion: "3.1.0-future", expectedVersion: "", wantState: domain.RunNotStarted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			program, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(program, "-test.run=^TestOpenCodeACPVersionFixtureProcess$")
			cmd.Dir = t.TempDir()
			cmd.Env = []string{
				"GORACE=atexit_sleep_ms=0",
				"AW_OPENCODE_VERSION_FIXTURE=" + tc.reportedVersion,
				"AW_OPENCODE_MODEL_FIXTURE=" + modelID,
			}
			w, err := startWire(ctx, cmd, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer w.close()
			conn := acpConnection{
				w: w, cancel: make(chan struct{}),
				openCodeModel: modelID, expectedVersion: tc.expectedVersion,
				accept:   func() error { return nil },
				activity: &activitySink{cwd: cmd.Dir, event: func(domain.ProviderEvent) error { return nil }},
			}
			result, err := conn.run(domain.RunRequest{CWD: cmd.Dir, Prompt: "hello"}, nil)
			if result.state != tc.wantState || (tc.wantState == domain.RunSucceeded) != (err == nil) {
				t.Fatalf("got state=%q err=%v, want state=%q", result.state, err, tc.wantState)
			}
		})
	}
}

func TestOpenCodeACPVersionFixtureProcess(t *testing.T) {
	version := os.Getenv("AW_OPENCODE_VERSION_FIXTURE")
	if version == "" {
		return
	}
	modelID := os.Getenv("AW_OPENCODE_MODEL_FIXTURE")
	scan := bufio.NewScanner(os.Stdin)
	for scan.Scan() {
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		if json.Unmarshal(scan.Bytes(), &req) != nil {
			os.Exit(2)
		}
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{
				"protocolVersion":   acpVersion,
				"agentCapabilities": map[string]any{"mcpCapabilities": map[string]any{"http": false}},
				"agentInfo":         map[string]any{"name": openCodeAdapterName, "version": version},
			}
		case "session/new":
			result = map[string]any{
				"sessionId": "oc-sess-1",
				"configOptions": []any{
					map[string]any{
						"id": "model", "type": "select", "currentValue": modelID,
						"options": []any{map[string]any{"value": modelID}},
					},
				},
			}
		case "session/prompt":
			_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
				"jsonrpc": acpJSONRPC,
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": "oc-sess-1",
					"update": map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]any{"type": "text", "text": "ok"},
					},
				},
			})
			result = map[string]any{"stopReason": "end_turn"}
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"jsonrpc": acpJSONRPC, "id": req.ID, "result": result})
	}
	os.Exit(0)
}

func TestOpenCodeConfiguredHTTPModelEndpoints(t *testing.T) {
	for _, endpoint := range []string{
		"http://localhost:8341", "http://127.0.0.1:8341/", "http://[::1]:8341", "http://127.0.0.2:8341",
		"http://192.168.1.45:8080/custom/api", "http://203.0.113.42:80/v1", "http://[fc00::1]/v1",
	} {
		if _, err := parseOpenCodeLocalModel(endpoint, "fixture-chat"); err != nil {
			t.Errorf("registration %s: %v", endpoint, err)
		}
		raw, _ := json.Marshal(map[string]any{"model": "local/fixture-chat", "providers": map[string]any{"local": map[string]any{"settings": map[string]any{"baseURL": endpoint}}}})
		var cfg openCodeHostConfig
		parseOpenCodeConfigJSON(raw, &cfg, func(string) {}, func(string) {})
		if !cfg.usesConfiguredModel() {
			t.Errorf("discovery %s: model unavailable", endpoint)
		}
	}
}

func TestOpenCodeConfiguredBrokerUsesBasePath(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != "/custom/api/chat/completions" || r.Method != http.MethodPost || r.Header.Get("Authorization") != "" {
			t.Error("unexpected upstream path or credential")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	model, err := parseOpenCodeLocalModel(strings.Replace(upstream.URL, "127.0.0.1", "localhost", 1)+"/custom/api/", "fixture-chat")
	if err != nil {
		t.Fatal(err)
	}
	var delivered atomic.Bool
	broker, transport := model.broker("private-token", &delivered)
	defer transport.CloseIdleConnections()
	r := httptest.NewRequest(http.MethodPost, openCodeModelRoute, strings.NewReader(`{"model":"fixture-chat","stream":true}`))
	r.Header.Set("Authorization", "Bearer private-token")
	rec := httptest.NewRecorder()
	broker.Handler.ServeHTTP(rec, r)
	if rec.Code != http.StatusOK || !delivered.Load() {
		t.Fatalf("relay = %d, delivered = %t", rec.Code, delivered.Load())
	}
}

func TestOpenCodeManagedHTTPModelScope(t *testing.T) {
	var calls, other atomic.Int32
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { other.Add(1) }))
	defer fallback.Close()
	const route = "/openai/api/chat/completions"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI != route || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer synthetic" ||
			r.Header.Get("X-Private") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("Proxy-Authorization") != "" {
			t.Error("wrong request scope")
		}
		if calls.Add(1) == 2 {
			http.Redirect(w, r, fallback.URL, http.StatusTemporaryRedirect)
			return
		}
		fmt.Fprint(w, "selected")
	}))
	defer upstream.Close()
	cfg := openCodeHostConfig{defaultModel: "selected/alias"}
	raw := fmt.Sprintf(`{"model":"fallback/default","providers":{"fallback":{"settings":{"baseURL":%q}},"selected":{"settings":{"baseURL":%q},"models":{"alias":{"modelID":"group/one"}}}}}`, fallback.URL, strings.Replace(upstream.URL, "127.0.0.1", "localhost", 1)+"/openai/api")
	parseOpenCodeConfigJSON([]byte(raw), &cfg, func(string) {}, func(string) {})
	proxy := adapterProxy{cfg: adapterProxyConfig{openCodeModel: cfg.httpModel, mcpToken: "workspace-only", requestTimeout: 5 * time.Second}}
	for _, tc := range []struct {
		path, id, auth string
		want           int
	}{
		{route + "?x", "group/one", "synthetic", 403},
		{route + "/other", "group/one", "synthetic", 403},
		{fallback.URL + route, "group/one", "synthetic", 403},
		{route, "group/wrong", "synthetic", 400},
		{route, "alias", "synthetic", 400},
		{route, "group/one", "workspace-only", 403},
		{route, "group/one", "synthetic", 200},
		{route, "group/one", "synthetic", 400},
	} {
		req := httptest.NewRequest("POST", tc.path, strings.NewReader(fmt.Sprintf(`{"model":%q}`, tc.id)))
		req.Header.Set("Authorization", "Bearer "+tc.auth)
		req.Header.Set("Cookie", "synthetic")
		req.Header.Set("X-Private", "synthetic")
		req.Header.Set("Proxy-Authorization", "synthetic")
		w := httptest.NewRecorder()
		proxy.handle(w, req)
		if w.Code != tc.want || w.Header().Get("Location") != "" || w.Code == 200 && w.Body.String() != "selected" {
			t.Errorf("request %s: response %d, want %d", tc.path, w.Code, tc.want)
		}
	}
	upstream.Close()
	req := httptest.NewRequest("POST", route, strings.NewReader(`{"model":"group/one"}`))
	w := httptest.NewRecorder()
	proxy.handle(w, req)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "无法连接已选择的 OpenCode 模型服务") {
		t.Fatalf("expected offline service error, got %d %q", w.Code, w.Body.String())
	}
	if calls.Load() != 2 || other.Load() != 0 {
		t.Errorf("selected calls=%d unexpected calls=%d", calls.Load(), other.Load())
	}
}

func TestOpenCodeManagedLoopbackProtocols(t *testing.T) {
	var calls atomic.Int32
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" && r.URL.Path != "/v1/messages" || r.Header.Get("X-Protocol") != "fixture" || r.Method != "POST" {
			t.Error("unexpected protocol request")
		}
		calls.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer service.Close()
	for _, tc := range []struct {
		pkg, endpoint, route string
		status               int
	}{
		{"@opencode/ai/providers/openai", service.URL, "/v1/responses", 204},
		{"@opencode/ai/providers/anthropic", service.URL, "/v1/messages", 204},
		{"@opencode/ai/providers/anthropic", service.URL, "/other", 403},
		{"@opencode/ai/providers/openai-compatible", service.URL, "/v1/responses", 403},
		{"@opencode/ai/providers/openai-compatible", "http://192.168.1.10:9012", "/v1/messages", 403},
		{"@opencode/ai/providers/anthropic", "http://192.168.1.10:9012", "/v1/messages", 403},
	} {
		cfg := openCodeHostConfig{}
		raw := fmt.Sprintf(`{"model":"p/group/one","providers":{"p":{"package":%q,"settings":{"baseURL":%q}}}}`, tc.pkg, tc.endpoint+"/v1")
		parseOpenCodeConfigJSON([]byte(raw), &cfg, func(string) {}, func(string) {})
		if tc.endpoint != service.URL && cfg.loopbackTarget != nil {
			t.Fatal("non-loopback address got unrestricted proxy")
		}
		proxy := adapterProxy{cfg: adapterProxyConfig{modelLoopbackTarget: cfg.loopbackTarget, openCodeModel: cfg.httpModel, requestTimeout: time.Second}, transport: &http.Transport{}}
		request := httptest.NewRequest("POST", tc.route, strings.NewReader(`{"model":"group/one"}`))
		request.Header.Set("X-Protocol", "fixture")
		rec := httptest.NewRecorder()
		proxy.handle(rec, request)
		proxy.transport.CloseIdleConnections()
		if rec.Code != tc.status {
			t.Errorf("%s %s %s: %d, want %d", tc.pkg, tc.endpoint, tc.route, rec.Code, tc.status)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("allowed calls = %d", calls.Load())
	}
}

func TestOpenCodeNoDefaultModelNeedsNativeCandidate(t *testing.T) {
	raw := []byte(`{"providers":{"p":{"package":"@opencode/ai/providers/openai-compatible","settings":{"baseURL":"http://localhost:8080/custom"},"models":{"group/one":{},"two":{}}}}}`)
	var cfg openCodeHostConfig
	parseOpenCodeConfigJSON(raw, &cfg, func(string) {}, func(string) {})
	if !cfg.usesConfiguredModel() || cfg.httpTarget() != nil || !cfg.confirmsConfiguredModel([]byte("other/model\np/group/one\n")) || cfg.confirmsConfiguredModel([]byte("other/two\np/unknown\n")) {
		t.Fatal("probe did not require an explicitly configured native candidate")
	}
	active := openCodeHostConfig{defaultModel: "p/group/one"}
	parseOpenCodeConfigJSON(raw, &active, func(string) {}, func(string) {})
	if active.httpModel == nil || active.httpModel.id != "group/one" || active.httpModel.Path != "/custom" {
		t.Fatal("member selection did not bind the configured endpoint")
	}
}
