package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func buildProductionOfflineFixture(t *testing.T) (string, []byte) {
	t.Helper()
	source := filepath.Join(t.TempDir(), "offline-fixture")
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", source, "./testdata/offlineadapter")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build offline adapter fixture: %v\n%s", err, out)
	}
	source, err := filepath.EvalSymlinks(source)
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	return source, binary
}

func requireProductionOfflineSandbox(t *testing.T) {
	t.Helper()
	if offlineSandboxAvailable() {
		return
	}
	if os.Getenv("AW_REQUIRE_OFFLINE_SANDBOX_TEST") == "1" {
		t.Fatal("offline kernel sandbox is required by this test run")
	}
	t.Skip("offline kernel sandbox is unavailable")
}

func TestProductionOfflineAdapters(t *testing.T) {
	requireProductionOfflineSandbox(t)
	source, fixture := buildProductionOfflineFixture(t)
	checksum := sha256.Sum256(fixture)
	protected := filepath.Join(t.TempDir(), "synthetic-credential")
	if err := os.WriteFile(protected, []byte("original fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	input, err := json.Marshal(map[string]string{"protected_file": protected, "address": listener.Addr().String()})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AW_ADAPTER_HOST_ONLY", "synthetic parent credential")
	for _, transport := range []AdapterTransport{TransportACP, TransportNonInteractive} {
		t.Run(string(transport), func(t *testing.T) {
			dir := t.TempDir()
			config, err := json.Marshal([]map[string]any{{
				"id": "offline-fixture", "version": "1.0.0", "path": source, "transport": transport,
				"sha256": hex.EncodeToString(checksum[:]),
			}})
			if err != nil {
				t.Fatal(err)
			}
			registry, err := NewProductionRegistry(nil, dir, string(config))
			if err != nil {
				t.Fatal(err)
			}
			defer registry.Close()
			status, err := registry.ProbeProvider(t.Context(), "offline-fixture")
			if err != nil || status.Install != domain.InstallPresent || status.Trust != domain.TrustedLocal ||
				status.Transport != string(transport) || status.Account != domain.AccountNotRequired || status.MCPToolRoute ||
				status.ObservedCapabilities != (domain.AdapterCapabilities{}) {
				t.Fatalf("pre-run status = %+v, err = %v", status, err)
			}
			req := domain.RunRequest{ProviderID: "offline-fixture", SessionID: "offline-verified", ClaimToken: "activity-claim",
				MCPToken: "activity-claim", MCPURL: "http://127.0.0.1:7310/api/v1/member-tools/mcp", Prompt: string(input),
				CWD: filepath.Dir(protected)}
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			var process domain.ProcessIdentity
			receipt, err := registry.Run(ctx, req, func(event domain.ProviderEvent) error {
				if event.Process != nil {
					process = *event.Process
				}
				return nil
			})
			if err != nil || receipt.State != domain.RunSucceeded || receipt.Text != "kernel proof" ||
				process.PID <= 1 || receipt.Process != process || receipt.Provider == nil ||
				receipt.Provider.Trust != domain.ProviderSandbox || receipt.Provider.Selection.Transport != string(transport) {
				t.Fatalf("sandboxed %s receipt = %+v, err = %v", transport, receipt, err)
			}
			children, err := os.ReadDir(filepath.Join(dir, "offline"))
			if err != nil || len(children) != 0 {
				t.Fatalf("private scope retained after terminal receipt: %v, err = %v", children, err)
			}
			body, err := os.ReadFile(protected)
			if err != nil || string(body) != "original fixture" {
				t.Fatalf("outside canary changed: %q, err = %v", body, err)
			}
			mode, err := os.Stat(protected)
			if err != nil || mode.Mode().Perm() != 0600 {
				t.Fatalf("outside canary permissions changed: %v, err = %v", mode, err)
			}
		})
	}
}

func TestProductionAdapterConfigIsClosed(t *testing.T) {
	dir := t.TempDir()
	sha := strings.Repeat("1", 64)
	good := fmt.Sprintf(`{"id":"local-test","path":"/missing-program","transport":"acp","version":"1.0.0","sha256":"%s"}`, sha)
	for _, raw := range []string{
		"null",
		good,
		"[" + strings.Replace(good, `"id":"local-test"`, `"id":"codex"`, 1) + "]",
		"[" + strings.Replace(good, `"id":"local-test"`, `"id":"pi"`, 1) + "]",
		"[" + strings.Replace(good, `"path":"/missing-program"`, `"path":"../missing-program"`, 1) + "]",
		"[" + strings.Replace(good, `"id":"local-test"`, `"id":"local-test","id":"another"`, 1) + "]",
		"[" + strings.Replace(good, `"transport":"acp"`, `"transport":"shell"`, 1) + "]",
		"[" + strings.Replace(good, `"transport":"acp"`, `"transport":"acp","args":["invalid\u0000arg"]`, 1) + "]",
		"[" + strings.Replace(good, `"version":"1.0.0"`, `"version":"1.0.0","env":["not an assignment"]`, 1) + "]",
		"[" + strings.Replace(good, sha, strings.Repeat("z", 64), 1) + "]",
		"[" + good + "," + good + "]",
	} {
		if _, err := NewProductionRegistry(nil, dir, raw); err == nil {
			t.Errorf("unexpected acceptance of invalid startup configuration: %s", raw)
		}
	}
	r, err := NewProductionRegistry(nil, dir, "["+good+"]")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	status, err := r.ProbeProvider(t.Context(), "local-test")
	if err != nil || status.Install != domain.InstallMissing || status.Account != domain.AccountUnknown {
		t.Fatalf("missing offline adapter status: %+v, err = %v", status, err)
	}
}

func TestProductionAdapterDigestRejectsChangedExecutable(t *testing.T) {
	requireProductionOfflineSandbox(t)
	dir := t.TempDir()
	source := filepath.Join(dir, "configured")
	_, body := buildProductionOfflineFixture(t)
	if err := os.WriteFile(source, body, 0700); err != nil {
		t.Fatal(err)
	}
	makeRegistry := func(sha [32]byte) *DriverRegistry {
		t.Helper()
		raw, err := json.Marshal([]map[string]any{{
			"id": "pinned-offline", "path": filepath.Join(dir, "missing"), "transport": "acp", "version": "1.0.0",
			"sha256": hex.EncodeToString(sha[:]),
		}})
		if err != nil {
			t.Fatal(err)
		}
		paths := map[string]string{"pinned-offline": source}
		r, err := NewProductionRegistry(paths, dir, string(raw))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = r.Close() })
		return r
	}
	want := sha256.Sum256(body)
	wrong := want
	wrong[0] ^= 0xff
	mismatch, registered := makeRegistry(wrong), makeRegistry(want)
	if status, err := mismatch.ProbeProvider(t.Context(), "pinned-offline"); err != nil || status.Install != domain.InstallIncompatible {
		t.Fatalf("mismatched expected checksum status: %+v, err = %v", status, err)
	}
	if status, err := registered.ProbeProvider(t.Context(), "pinned-offline"); err != nil || status.Install != domain.InstallPresent {
		t.Fatalf("registered executable status: %+v, err = %v", status, err)
	}
	if err := os.WriteFile(source, []byte("substituted executable"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, r := range []*DriverRegistry{mismatch, registered} {
		status, err := r.ProbeProvider(t.Context(), "pinned-offline")
		if err != nil || status.Install != domain.InstallIncompatible || status.ObservedCapabilities.Sandbox {
			t.Fatalf("replaced executable status: %+v, err = %v", status, err)
		}
		req := domain.RunRequest{ProviderID: "pinned-offline", SessionID: "pin-test", ClaimToken: "test-claim", Prompt: "test", CWD: dir}
		receipt, err := r.Run(t.Context(), req, func(domain.ProviderEvent) error {
			t.Error("pinned mismatch launched an executable")
			return nil
		})
		if !errors.Is(err, domain.Unavailable) || receipt.State != domain.RunNotStarted {
			t.Fatalf("replaced executable launched: %+v err = %v", receipt, err)
		}
	}
}

func buildPolicyAdapterFixture(t *testing.T) string {
	t.Helper()
	srcDir := t.TempDir()
	mainGo := filepath.Join(srcDir, "main.go")
	outBin := filepath.Join(t.TempDir(), "policy-fixture")
	const program = `package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

func main() {
	scanner := bufio.NewScanner(os.Stdin)
	if !scanner.Scan() {
		os.Exit(11)
	}
	var initReq struct{ ID int }
	if json.Unmarshal(scanner.Bytes(), &initReq) != nil {
		os.Exit(12)
	}
	enc := json.NewEncoder(os.Stdout)
	_ = enc.Encode(map[string]any{
		"jsonrpc": "2.0", "id": initReq.ID,
		"result": map[string]any{
			"protocolVersion": 1,
			"agentCapabilities": map[string]any{
				"mcpCapabilities": map[string]bool{"http": true},
			},
		},
	})
	if !scanner.Scan() {
		os.Exit(13)
	}
	var newReq struct {
		ID     int
		Params struct {
			CWD        string ` + "`json:\"cwd\"`" + `
			MCPServers []struct {
				URL     string ` + "`json:\"url\"`" + `
				Headers []struct{ Name, Value string } ` + "`json:\"headers\"`" + `
			} ` + "`json:\"mcpServers\"`" + `
		}
	}
	if json.Unmarshal(scanner.Bytes(), &newReq) != nil {
		os.Exit(14)
	}
	_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": newReq.ID, "result": map[string]string{"sessionId": "policy-sess"}})
	if !scanner.Scan() {
		os.Exit(15)
	}
	var promptReq struct {
		ID     int
		Params struct {
			Prompt []struct{ Text string }
		}
	}
	if json.Unmarshal(scanner.Bytes(), &promptReq) != nil || len(promptReq.Params.Prompt) == 0 {
		os.Exit(16)
	}
	outside := promptReq.Params.Prompt[len(promptReq.Params.Prompt)-1].Text
	_, err := os.ReadFile(outside)
	var errno syscall.Errno
	_ = errors.As(err, &errno)
	if err := os.WriteFile(filepath.Join(newReq.Params.CWD, "outside-errno.txt"), fmt.Appendf(nil, "%d", errno), 0600); err != nil {
		os.Exit(18)
	}
	want := os.ErrPermission
	if runtime.GOOS == "linux" {
		want = os.ErrNotExist
	}
	if !errors.Is(err, want) {
		os.Exit(17)
	}
	if err := os.WriteFile(filepath.Join(newReq.Params.CWD, "workspace-written.txt"), []byte("ok"), 0600); err != nil {
		os.Exit(18)
	}
	if len(newReq.Params.MCPServers) != 1 {
		os.Exit(19)
	}
	srv := newReq.Params.MCPServers[0]
	req, err := http.NewRequest(http.MethodPost, srv.URL, strings.NewReader(` + "`{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"ping\"}`" + `))
	if err != nil {
		os.Exit(20)
	}
	for _, h := range srv.Headers {
		req.Header.Set(h.Name, h.Value)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		os.Exit(21)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	text := fmt.Sprintf("policy_ok:%s:proxy=%t", strings.TrimSpace(string(body)), os.Getenv("HTTPS_PROXY") != "")
	_ = enc.Encode(map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/update",
		"params": map[string]any{
			"sessionId": "policy-sess",
			"update": map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]string{"type": "text", "text": text},
			},
		},
	})
	_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": promptReq.ID, "result": map[string]string{"stopReason": "end_turn"}})
}
`
	if err := os.WriteFile(mainGo, []byte(program), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", outBin, mainGo)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build policy fixture: %v\n%s", err, out)
	}
	resolved, err := filepath.EvalSymlinks(outBin)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

func TestProductionAdapterUnblockedRuntimeBindingAndPolicy(t *testing.T) {
	requireProductionOfflineSandbox(t)
	_, offlineBody := buildProductionOfflineFixture(t)
	dir := t.TempDir()
	bin := filepath.Join(dir, "runtime-bound-offline")
	if err := os.WriteFile(bin, offlineBody, 0700); err != nil {
		t.Fatal(err)
	}
	cfg, err := json.Marshal([]map[string]any{{
		"id":        "external-policy",
		"name":      "Claude Offline Policy Test",
		"path":      bin,
		"version":   "2.1.0",
		"transport": "acp",
	}})
	if err != nil {
		t.Fatal(err)
	}
	registry, err := NewProductionRegistry(nil, dir, string(cfg))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = registry.Close() })

	status, err := registry.ProbeProvider(t.Context(), "external-policy")
	wantHash := sha256.Sum256(offlineBody)
	if err != nil || status.Install != domain.InstallPresent || status.DisplayName != "Claude Offline Policy Test" ||
		status.ExecutableIdentity != "sha256:"+hex.EncodeToString(wantHash[:]) {
		t.Fatalf("runtime-bound adapter status = %+v, err = %v", status, err)
	}

	if err := os.WriteFile(bin, []byte("swapped-binary"), 0700); err != nil {
		t.Fatal(err)
	}
	afterSwap, err := registry.ProbeProvider(t.Context(), "external-policy")
	if err != nil || afterSwap.Install != domain.InstallIncompatible {
		t.Fatalf("post-swap status = %+v, err = %v", afterSwap, err)
	}
	if _, runErr := registry.Run(t.Context(), domain.RunRequest{
		ProviderID: "external-policy", SessionID: "s1", ClaimToken: "c1", Prompt: "test", CWD: dir,
	}, func(domain.ProviderEvent) error { return nil }); !errors.Is(runErr, domain.Unavailable) {
		t.Fatalf("expected swapped binary run failure, got err=%v", runErr)
	}

	policyBin := buildPolicyAdapterFixture(t)
	policyDir := filepath.Join(t.TempDir(), strings.Repeat("workspace-", 12))
	policyCfg, err := json.Marshal([]map[string]any{{
		"id":        "policy-fixture",
		"name":      "OpenCode Policy Fixture",
		"path":      policyBin,
		"version":   "1.2.3",
		"transport": "acp",
		"workspace": true,
		"mcp":       true,
		"network":   true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	policyReg, err := NewProductionRegistry(nil, policyDir, string(policyCfg))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = policyReg.Close() })

	pStatus, err := policyReg.ProbeProvider(t.Context(), "policy-fixture")
	if err != nil || pStatus.Install != domain.InstallPresent || !pStatus.MCPToolRoute {
		t.Fatalf("policy adapter status = %+v, err = %v", pStatus, err)
	}

	var mcpCalled atomic.Bool
	mcpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != domain.MemberMCPPath || r.Header.Get("Authorization") != "Bearer policy-claim" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		mcpCalled.Store(true)
		_, _ = w.Write([]byte("mcp-ok"))
	}))
	defer mcpServer.Close()
	outside := filepath.Join(t.TempDir(), "outside-secret")
	if err := os.WriteFile(outside, []byte("keep-private"), 0600); err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	req := domain.RunRequest{
		ProviderID: "policy-fixture",
		SessionID:  "policy-run",
		ClaimToken: "policy-claim",
		MCPToken:   "policy-claim",
		MCPURL:     mcpServer.URL + domain.MemberMCPPath,
		Prompt:     outside,
		CWD:        work,
	}
	receipt, err := policyReg.Run(t.Context(), req, func(domain.ProviderEvent) error { return nil })
	if raw, probeErr := os.ReadFile(filepath.Join(work, "outside-errno.txt")); probeErr == nil {
		t.Logf("ACP fixture outside read errno=%s", raw)
	}
	if err != nil || receipt.State != domain.RunSucceeded || receipt.Text != "policy_ok:mcp-ok:proxy=true" ||
		!mcpCalled.Load() || receipt.Provider == nil || receipt.Provider.Trust != domain.ProviderSandbox {
		t.Fatalf("policy adapter run = %+v, mcpCalled=%t, err = %v", receipt, mcpCalled.Load(), err)
	}
	req.NetworkMode = domain.NetworkOffline
	mcpCalled.Store(false)
	offline, err := policyReg.Run(t.Context(), req, func(domain.ProviderEvent) error { return nil })
	if err != nil || offline.State != domain.RunSucceeded || offline.Text != "policy_ok:mcp-ok:proxy=false" || !mcpCalled.Load() {
		t.Fatalf("explicit offline mode failed to separate egress and member tools: state=%s err=%v", offline.State, err)
	}
	if data, err := os.ReadFile(filepath.Join(work, "workspace-written.txt")); err != nil || string(data) != "ok" {
		t.Fatalf("workspace write missing: data=%q err=%v", data, err)
	}
}

func TestNativeWorkerInspectionWithoutLauncher(t *testing.T) {
	dir := t.TempDir()
	r := testRegistry(t, nil, dir)
	worker := domain.NativeWorkerIdentity{PID: 42, StartedAt: "fixture"}
	if state, err := r.InspectTerminal(t.Context(), "removed", domain.TerminalLease{Worker: worker}); err != nil || state != domain.ProcessMismatch {
		t.Fatalf("invalid worker incorrectly accepted: %s %v", state, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := r.InspectNativeWorker(ctx, worker); !errors.Is(err, context.Canceled) {
		t.Fatalf("missing worker verification: %v", err)
	}
}

func TestAdapterProxyForwardsOnlyBoundMemberRequests(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.RequestURI != domain.MemberMCPPath || r.Header.Get("Authorization") != "Bearer "+fixtureClaim {
			t.Error("unexpected upstream member request")
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	start := func(path string) (*adapterProxy, error) {
		t.Helper()
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		return newAdapterProxyOnListener(t.Context(), listener, adapterProxyConfig{mcpURL: server.URL + path, mcpToken: fixtureClaim})
	}
	if proxy, err := start(retiredMCPPath); !errors.Is(err, domain.Invalid) || proxy != nil {
		t.Fatal("retired upstream was accepted")
	}
	proxy, err := start(domain.MemberMCPPath)
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	client := &http.Client{Transport: &http.Transport{}, Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()
	for _, tc := range []struct {
		path   string
		claims []string
		status int
	}{
		{retiredMCPPath, []string{fixtureClaim}, http.StatusForbidden},
		{domain.MemberMCPPath + "?", []string{fixtureClaim}, http.StatusForbidden},
		{"/api/v1/%6dember-tools/mcp", []string{fixtureClaim}, http.StatusForbidden},
		{domain.MemberMCPPath, nil, http.StatusUnauthorized},
		{domain.MemberMCPPath, []string{"other"}, http.StatusUnauthorized},
		{domain.MemberMCPPath, []string{fixtureClaim, "other"}, http.StatusUnauthorized},
		{domain.MemberMCPPath, []string{fixtureClaim}, http.StatusOK},
	} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+proxy.listener.Addr().String()+tc.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, claim := range tc.claims {
			req.Header.Add("Authorization", "Bearer "+claim)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != tc.status {
			t.Fatalf("POST %s returned %d, want %d", tc.path, resp.StatusCode, tc.status)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("received %d upstream requests, want just the authorized call", calls.Load())
	}
}

func TestAdapterProxyRevokedWithExecution(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cfg := adapterProxyConfig{allowPublicEgress: true, mcpURL: fixtureMCPURL, mcpToken: fixtureClaim}
	var proxy *adapterProxy
	var err error
	switch runtime.GOOS {
	case "darwin":
		proxy, _, err = startDarwinAdapterProxy(ctx, cfg)
	case "linux":
		proxy, _, err = startLinuxAdapterProxy(ctx, filepath.Join(t.TempDir(), "proxy.sock"), cfg)
	default:
		t.Skip("不支持本机隔离代理")
	}
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	select {
	case <-proxy.served:
		t.Fatal("proxy stopped before the run")
	default:
	}
	cancel()
	select {
	case <-proxy.served:
		if !errors.Is(proxy.ctx.Err(), context.Canceled) {
			t.Fatal("proxy context still live after run")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("proxy kept serving after cancellation while retaining the run directory")
	}
}
