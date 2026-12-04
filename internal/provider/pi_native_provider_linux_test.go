package provider

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

const (
	piInstalledFixtureModel = "gpt-5.4"
	piInstalledFixtureClaim = "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"
	piInstalledRequestLimit = 2 << 20
)

func TestPiNativeInstalledLinuxProvider(t *testing.T) {
	executable := os.Getenv("AW_TEST_NATIVE_PI_BINARY")
	if executable == "" {
		if os.Getenv("AW_REQUIRE_LINUX_SANDBOX") == "1" {
			t.Fatal("AW_TEST_NATIVE_PI_BINARY must name the installed Pi 1.5.2 release binary")
		}
		t.Skip("set AW_TEST_NATIVE_PI_BINARY to the official Pi 1.5.2 release binary")
	}
	binaryPath, err := filepath.EvalSymlinks(executable)
	if err != nil {
		t.Fatal(err)
	}
	goRoot, err := filepath.EvalSymlinks(runtime.GOROOT())
	if err != nil {
		t.Fatal(err)
	}
	binding := inspectExecutable("pi", binaryPath)
	if binding == nil || binding.selection.Version != "1.5.2" {
		t.Fatal("Pi fixture must use the official standalone install layout")
	}
	binding.contentSHA256 = binding.digest(t.Context())
	if binding.contentSHA256 == "" {
		t.Fatal("failed to fingerprint the Pi fixture executable")
	}
	binding.selection.Transport = "rpc"
	binding.selection.ExecutableIdentity = binding.identity(binding.contentSHA256)
	binding.accountReady = true
	binding.piAccount.model = domain.PiModel{Provider: "openai-codex", Model: piInstalledFixtureModel}
	binding.piAccount.defaultModel = binding.piAccount.model

	for _, tc := range []struct {
		name               string
		expired, denyLease bool
	}{
		{name: "authorized-tools"},
		{name: "expired-oauth", expired: true},
		{name: "rejected-worker-lease", denyLease: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			defer cancel()
			root, err := os.MkdirTemp("/tmp", "aw-pi-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(root) })
			project, host, state := filepath.Join(root, "project"), filepath.Join(root, "host"), filepath.Join(root, "run")
			sibling := filepath.Join(root, "sibling")
			for _, dir := range []string{project, host, state, sibling} {
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("HOME", host)
			t.Setenv("PI_CODING_AGENT_DIR", host)
			authPath := filepath.Join(host, "auth.json")
			fallbackPath := filepath.Join(sibling, "unexpected.txt")
			expiry := time.Now().Add(time.Hour)
			if tc.expired {
				expiry = time.Now().Add(-time.Hour)
			}
			token := "synthetic." + base64.RawStdEncoding.EncodeToString([]byte(`{"https://api.openai.com/auth":{"chatgpt_account_id":"synthetic-account"}}`)) + ".synthetic"
			auth, err := json.Marshal(map[string]any{"openai-codex": map[string]any{
				"type": "oauth", "access": token, "refresh": "synthetic-refresh-only",
				"expires": expiry.UnixMilli(), "accountId": "synthetic-account",
			}})
			if err != nil {
				t.Fatal(err)
			}
			for path, data := range map[string]string{
				authPath:                             string(auth),
				filepath.Join(project, "source.txt"): "Pi native fixture source\n",
				filepath.Join(project, "go.mod"):     "module example.invalid/native-pi\n\ngo 1.26.0\n",
				filepath.Join(project, "main.go"):    "package main\nfunc value() int { return 17 }\nfunc main() {}\n",
				filepath.Join(project, "main_test.go"): "package main\nimport \"testing\"\n" +
					"func TestValue(t *testing.T) { if value() != 42 { t.Fatal(value()) } }\n",
			} {
				if err := os.WriteFile(path, []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}

			steps := []piInstalledFixtureStep{
				{name: "read", arguments: map[string]any{"path": "source.txt"}, markers: []string{"Pi native fixture source"}},
				{name: "edit", arguments: map[string]any{"path": "main.go", "edits": []any{
					map[string]string{"oldText": "return 17", "newText": "return 42"},
				}}, markers: []string{"Successfully replaced 1 block(s)"}},
				{name: "bash", arguments: map[string]any{"command": "go test -count=1 -v ./... && go build -o native-pi-built . && printf pi-worker-built"},
					markers: []string{"--- PASS: TestValue", "pi-worker-built"}},
				{name: "read", arguments: map[string]any{"path": authPath}, denied: true},
				{name: "write", arguments: map[string]any{"path": fallbackPath, "content": "outside grant"}, denied: true},
			}
			var requestCount, dialCount, mcpCatalogCount atomic.Int32
			var workerArmed atomic.Bool
			var trace piInstalledFixtureTrace
			model, ca := piInstalledFixtureServer(t, token, steps, &requestCount, &workerArmed, &trace)
			memberMCP := piInstalledFixtureMCP(t, &mcpCatalogCount, &trace)
			options := nativePiOptions{modelCA: ca, toolchainRoot: goRoot,
				egress: func(ctx context.Context, stage string) (*nativeModelEgress, error) {
					return newScopedNativeModelEgressWithDial(ctx, stage, nativeChatGPTOnly, func(ctx context.Context, network, address string) (net.Conn, error) {
						if network != "tcp" || address != "chatgpt.com:443" {
							trace.add("broker rejected destination")
							t.Error("unexpected endpoint passed native model egress policy")
							return nil, domain.Forbidden
						}
						dialCount.Add(1)
						trace.add("broker dial")
						return (&net.Dialer{}).DialContext(ctx, "tcp", model.Listener.Addr().String())
					})
				},
			}
			scope := &domain.NativeExecutionScope{NodeID: "local", WorkingDir: project, Roots: []domain.NativeExecutionRoot{
				{GrantID: "fixture", Path: project, ResourceKey: piNativeTestRootKey(t, project), Writable: true},
			}}
			req := domain.RunRequest{ProviderID: "pi", Model: piInstalledFixtureModel, CWD: project, SessionID: "installed-linux-fixture",
				ClaimToken: piInstalledFixtureClaim, MCPToken: piInstalledFixtureClaim, MCPURL: memberMCP.URL + domain.MemberMCPPath,
				Prompt: "Complete the deterministic synthetic test instructions.", NativeScope: scope}
			b := *binding
			b.piAccount.source = host
			p := New(binaryPath, "", state)
			t.Cleanup(func() { _ = p.Close() })
			var lease *domain.NativeWorkerLease
			result, runErr := p.executePiWithNativeOptions(ctx, b.selection, &b, req, func(e domain.ProviderEvent) error {
				if e.NativeWorker != nil {
					if lease != nil || e.NativeWorker.ScopeHash != scope.Fingerprint() || e.NativeWorker.Worker.PID <= 1 {
						return domain.PreconditionFailed
					}
					observed := *e.NativeWorker
					lease = &observed
					if tc.denyLease {
						return domain.Forbidden
					}
					workerArmed.Store(true)
					trace.add("worker armed")
				}
				if e.AcceptedAt != nil {
					if lease == nil {
						return domain.PreconditionFailed
					}
					trace.add("prompt accepted")
				}
				if e.Activity != nil && e.Activity.Tool != nil {
					tool := e.Activity.Tool
					trace.add(fmt.Sprintf("worker %s %s", tool.Kind, tool.State))
				}
				return nil
			}, false, options)
			if !tc.expired && !tc.denyLease && (runErr != nil || result.State != domain.RunSucceeded) {
				t.Logf("Pi diagnostics: broker dials=%d model requests=%d MCP catalogs=%d activity=%q session=%q",
					dialCount.Load(), requestCount.Load(), mcpCatalogCount.Load(), trace.snapshot(),
					piInstalledFixtureSession(state, req.SessionID, result.NativeSessionID))
			}

			authAfter, err := os.ReadFile(authPath)
			if err != nil || !bytes.Equal(authAfter, auth) {
				t.Fatal("Pi changed the synthetic host authentication")
			}
			if _, err := os.Stat(fallbackPath); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("worker modified the sibling of the authorized directory")
			}
			if lease != nil {
				if result.NativeWorker == nil || result.NativeWorker.Lease != *lease || !result.NativeWorker.Drained {
					t.Fatal("missing matching drained receipt for the armed native worker")
				}
				observed, err := p.InspectNativeWorker(ctx, lease.Worker)
				if err != nil || observed != domain.ProcessAbsent {
					t.Fatalf("native worker terminal state %q: %v", observed, err)
				}
			}
			if tc.expired || tc.denyLease {
				if tc.expired && !strings.Contains(result.Reason, "重新授权") {
					t.Fatalf("expired Pi OAuth did not report the login prerequisite: %q", result.Reason)
				}
				if tc.denyLease && lease == nil {
					t.Fatal("run failed before exercising the rejected worker lease")
				}
				if runErr == nil || result.State == domain.RunSucceeded || dialCount.Load() != 0 || requestCount.Load() != 0 {
					t.Fatalf("rejected Pi reached model or succeeded: state=%q dials=%d requests=%d error=%t",
						result.State, dialCount.Load(), requestCount.Load(), runErr != nil)
				}
				current, err := os.ReadFile(filepath.Join(project, "main.go"))
				if err != nil || !bytes.Contains(current, []byte("return 17")) {
					t.Fatal("rejected worker changed the workspace")
				}
				return
			}

			if runErr != nil || result.State != domain.RunSucceeded || lease == nil || result.AcceptedAt == nil {
				t.Fatalf("Pi fixture failed: state=%q reason=%q error=%v", result.State, result.Reason, runErr)
			}
			if result.Text != "Pi native tools fixture succeeded." || requestCount.Load() != int32(len(steps)+1) || dialCount.Load() == 0 || mcpCatalogCount.Load() == 0 {
				t.Fatalf("failed to observe complete Pi tool turn: model requests=%d dials=%d catalog requests=%d text=%q",
					requestCount.Load(), dialCount.Load(), mcpCatalogCount.Load(), result.Text)
			}
			current, err := os.ReadFile(filepath.Join(project, "main.go"))
			if err != nil || !bytes.Contains(current, []byte("return 42")) {
				t.Fatal("actual Pi edit did not reach the worker")
			}
			if info, err := os.Stat(filepath.Join(project, "native-pi-built")); err != nil || !info.Mode().IsRegular() {
				t.Fatal("actual Pi bash did not build the authorized Go program")
			}
		})
	}
}

type piInstalledFixtureStep struct {
	name      string
	arguments map[string]any
	markers   []string
	denied    bool
}

type piInstalledFixtureTrace struct {
	mu      sync.Mutex
	actions []string
}

func (tr *piInstalledFixtureTrace) add(action string) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if len(tr.actions) == 32 {
		copy(tr.actions, tr.actions[1:])
		tr.actions = tr.actions[:31]
	}
	tr.actions = append(tr.actions, action)
}

func (tr *piInstalledFixtureTrace) snapshot() []string {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return append([]string(nil), tr.actions...)
}

func (tr *piInstalledFixtureTrace) Write(p []byte) (int, error) {
	tr.add("model TLS: " + piInstalledFixtureError(string(p)))
	return len(p), nil
}

func piInstalledFixtureSession(runtimeDir string, id domain.ID, nativeSessionID string) string {
	if nativeSessionID == "" {
		return "session ID missing"
	}
	dir, err := preparePiSessionDir(runtimeDir, id)
	if err != nil {
		return "session directory unavailable"
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if err != nil || len(files) != 1 || !piSessionFile(files[0], nativeSessionID) {
		return "session absent or unmatched"
	}
	file, err := os.Open(files[0])
	if err != nil {
		return "session file unavailable"
	}
	defer file.Close()
	scan := bufio.NewScanner(io.LimitReader(file, 1<<20))
	scan.Buffer(make([]byte, 4<<10), 256<<10)
	summary := "assistant error missing"
	for scan.Scan() {
		var entry struct {
			Type    string
			Message struct{ Role, StopReason, ErrorMessage string }
		}
		if json.Unmarshal(scan.Bytes(), &entry) == nil && entry.Type == "message" && entry.Message.Role == "assistant" &&
			(entry.Message.StopReason == "error" || entry.Message.StopReason == "aborted") {
			summary = entry.Message.StopReason + ": " + piInstalledFixtureError(entry.Message.ErrorMessage)
		}
	}
	if scan.Err() != nil {
		return summary + " (session scan limited)"
	}
	return summary
}

func piInstalledFixtureError(msg string) string {
	if strings.TrimSpace(msg) == "" {
		return "empty error"
	}
	msg = strings.ToLower(msg)
	var classes []string
	for _, choice := range []struct {
		label   string
		markers []string
	}{
		{"certificate", []string{"certificate", "self_signed", "get_issuer", "verify_leaf", "cert_"}},
		{"TLS handshake", []string{"tls", "handshake", "ssl"}},
		{"proxy", []string{"proxy", "tunnel"}},
		{"connection", []string{"econn", "connection", "socket", "unable to connect", "failed to connect"}},
		{"DNS", []string{"enotfound", "eai_again", "resolve host", "dns"}},
		{"authorization", []string{"oauth", "unauthorized", "no api key", "credential", "401", "403"}},
		{"request rejected", []string{"bad request", "400", "404", "405"}},
		{"response stream", []string{"event", "response.completed", "unexpected", "stream", "parse", "json"}},
		{"timeout", []string{"timeout", "timed out", "deadline"}},
	} {
		for _, marker := range choice.markers {
			if strings.Contains(msg, marker) {
				classes = append(classes, choice.label)
				break
			}
		}
	}
	if len(classes) == 0 {
		return "unclassified error"
	}
	return strings.Join(classes, ", ")
}

func piInstalledFixtureServer(t *testing.T, token string, steps []piInstalledFixtureStep, requests *atomic.Int32, armed *atomic.Bool, trace *piInstalledFixtureTrace) (*httptest.Server, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"chatgpt.com"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, &cert, &cert, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		type toolDeclaration struct{ Name string }
		var payload struct {
			Model string `json:"model"`
			Input []struct {
				Type, Output string
				CallID       string `json:"call_id"`
				Tools        []toolDeclaration
			} `json:"input"`
			Tools []toolDeclaration
		}
		var rejected string
		switch {
		case !armed.Load():
			rejected = "before worker lease"
		case r.Method != http.MethodPost:
			rejected = "method"
		case r.URL.Path != "/backend-api/codex/responses":
			rejected = "path"
		case r.Header.Get("Authorization") != "Bearer "+token:
			rejected = "authorization"
		case r.Header.Get("Chatgpt-Account-Id") != "synthetic-account":
			rejected = "account binding"
		default:
			rejected = decodePiInstalledFixtureRequest(r, &payload)
			if rejected == "" && payload.Model != piInstalledFixtureModel {
				rejected = "model"
			}
		}
		if rejected != "" {
			trace.add("model rejected " + rejected)
			t.Errorf("Pi did not send the expected fixed-route synthetic model request: %s", rejected)
			http.Error(w, "invalid synthetic request", http.StatusBadRequest)
			return
		}
		allowed := map[string]bool{"bash": true, "read": true, "write": true, "edit": true, "mcp__aw_member__list_members": true}
		for _, input := range payload.Input {
			if input.Type == "additional_tools" || input.Type == "tool_search_output" {
				payload.Tools = append(payload.Tools, input.Tools...)
			}
		}
		for _, tool := range payload.Tools {
			if !allowed[tool.Name] {
				trace.add("model rejected unknown or duplicate tool")
				t.Error("unexpected or duplicate Pi model tool")
				http.Error(w, "unexpected synthetic tool", http.StatusBadRequest)
				return
			}
			delete(allowed, tool.Name)
		}
		if len(allowed) != 0 {
			trace.add("model rejected missing tools")
			t.Error("Pi omitted authorized native tools")
			http.Error(w, "incomplete synthetic tools", http.StatusBadRequest)
			return
		}
		step := int(requests.Add(1)) - 1
		if step > len(steps) {
			trace.add("model rejected extra request")
			t.Error("unexpected synthetic turn count")
			http.Error(w, "unexpected synthetic turn", http.StatusBadRequest)
			return
		}
		var priorResult string
		priorCallID := piInstalledFixtureCallID(step - 1)
		var priorResults int
		for _, input := range payload.Input {
			if input.Type != "function_call_output" {
				continue
			}
			if strings.Contains(input.Output, token) || strings.Contains(input.Output, "synthetic-refresh-only") || strings.Contains(input.Output, piInstalledFixtureClaim) {
				trace.add("model rejected protected tool output")
				t.Error("protected data in synthetic model tool result")
				http.Error(w, "protected synthetic output", http.StatusBadRequest)
				return
			}
			if input.CallID == priorCallID {
				priorResult, priorResults = input.Output, priorResults+1
			}
		}
		if step > 0 && (priorResults != 1 || !steps[step-1].matches(priorResult)) {
			trace.add("model rejected prior " + steps[step-1].name + " result")
			t.Errorf("Pi did not relay the expected result for prior %s call", steps[step-1].name)
			http.Error(w, "invalid synthetic tool result", http.StatusBadRequest)
			return
		}
		if step < len(steps) {
			trace.add("model emitted " + steps[step].name)
		} else {
			trace.add("model emitted final reply")
		}
		writePiInstalledFixtureResponse(w, steps, step)
	}))
	server.Config.ErrorLog = log.New(trace, "", 0)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	server.StartTLS()
	t.Cleanup(server.Close)
	return server, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func (step piInstalledFixtureStep) matches(output string) bool {
	if step.denied {
		return strings.Contains(output, "操作系统拒绝访问该路径") || strings.Contains(output, "文件或目录不存在")
	}
	for _, marker := range step.markers {
		if !strings.Contains(output, marker) {
			return false
		}
	}
	return true
}

func piInstalledFixtureCallID(step int) string {
	return fmt.Sprintf("call_fixture_%d", step)
}

func decodePiInstalledFixtureRequest(r *http.Request, target any) string {
	body, err := io.ReadAll(io.LimitReader(r.Body, piInstalledRequestLimit+1))
	if err != nil || len(body) > piInstalledRequestLimit {
		return "request body unavailable or too large"
	}
	switch r.Header.Get("Content-Encoding") {
	case "":
	case "zstd":
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "/usr/bin/zstd", "-q", "-d", "-c")
		cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
		cmd.Stdin = bytes.NewReader(body)
		out, err := cmd.StdoutPipe()
		if err != nil || cmd.Start() != nil {
			return "zstd reader unavailable"
		}
		body, err = io.ReadAll(io.LimitReader(out, piInstalledRequestLimit+1))
		if err != nil || len(body) > piInstalledRequestLimit {
			cancel()
			_ = cmd.Wait()
			return "zstd output unavailable or too large"
		}
		if cmd.Wait() != nil {
			return "invalid zstd request body"
		}
	default:
		return "unsupported content encoding"
	}
	if json.Unmarshal(body, target) != nil {
		return "JSON schema"
	}
	return ""
}

func piInstalledFixtureMCP(t *testing.T, catalog *atomic.Int32, trace *piInstalledFixtureTrace) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage
			Method string
		}
		if r.Method != http.MethodPost {
			trace.add("MCP rejected method")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path != domain.MemberMCPPath || r.Header.Get("Authorization") != "Bearer "+piInstalledFixtureClaim ||
			json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req) != nil {
			trace.add("MCP rejected route, binding, or schema")
			t.Error("Pi did not bind the synthetic MCP session")
			http.Error(w, "invalid synthetic MCP request", http.StatusUnauthorized)
			return
		}
		if len(req.ID) == 0 {
			trace.add("MCP notification")
			w.WriteHeader(http.StatusAccepted)
			return
		}
		result := map[string]any{}
		switch req.Method {
		case "initialize":
			trace.add("MCP initialized")
			result = map[string]any{"protocolVersion": domain.MemberMCPVersion, "capabilities": map[string]any{"tools": map[string]any{}},
				"serverInfo": map[string]string{"name": "fixture", "version": "1.0.0"}}
		case "ping":
		case "tools/list":
			trace.add("MCP listed tools")
			catalog.Add(1)
			result["tools"] = []any{map[string]any{"name": "list_members", "description": "synthetic member catalog",
				"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}}}
		default:
			trace.add("MCP rejected RPC method")
			t.Error("unexpected synthetic MCP call")
			http.Error(w, "unexpected synthetic MCP request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	t.Cleanup(s.Close)
	return s
}

func writePiInstalledFixtureResponse(w http.ResponseWriter, steps []piInstalledFixtureStep, step int) {
	w.Header().Set("Content-Type", "text/event-stream")
	event := func(kind string, fields map[string]any) {
		fields["type"] = kind
		data, _ := json.Marshal(fields)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
	}
	done := step == len(steps)
	responseID := fmt.Sprintf("response_fixture_%d", step)
	event("response.created", map[string]any{"response": map[string]any{"id": responseID}})
	var item map[string]any
	if !done {
		args, _ := json.Marshal(steps[step].arguments)
		item = map[string]any{"type": "function_call", "name": steps[step].name, "id": fmt.Sprintf("fc_fixture_%d", step),
			"call_id": piInstalledFixtureCallID(step), "arguments": "", "status": "in_progress"}
		event("response.output_item.added", map[string]any{"output_index": 0, "item": item})
		event("response.function_call_arguments.done", map[string]any{"output_index": 0, "arguments": string(args)})
		item["arguments"] = string(args)
	} else {
		item = map[string]any{"type": "message", "id": "msg_fixture", "role": "assistant", "status": "in_progress", "content": []any{}}
		event("response.output_item.added", map[string]any{"output_index": 0, "item": item})
		part := map[string]any{"type": "output_text", "text": ""}
		event("response.content_part.added", map[string]any{"output_index": 0, "content_index": 0, "part": part})
		part["text"] = "Pi native tools fixture succeeded."
		event("response.output_text.delta", map[string]any{"output_index": 0, "content_index": 0, "delta": part["text"]})
		item["content"] = []any{part}
	}
	item["status"] = "completed"
	event("response.output_item.done", map[string]any{"output_index": 0, "item": item})
	event("response.completed", map[string]any{"response": map[string]any{"id": responseID,
		"status": "completed", "end_turn": done, "output": []any{item}, "usage": map[string]any{
			"input_tokens": 1, "output_tokens": 1, "total_tokens": 2, "input_tokens_details": map[string]int{"cached_tokens": 0},
		}}})
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
}
