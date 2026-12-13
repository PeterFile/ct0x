package provider

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
)

const ordinaryFixtureReply = "Linux ordinary Codex synthetic response"

func TestNativeCodexLinuxOrdinaryRegistryRejectsUnboundLaunch(t *testing.T) {
	root := t.TempDir()
	base := New("", fixture(t, "codex", "ok"), root)
	registry, err := NewProductionRegistry(base, root, "")
	if err != nil {
		t.Fatal(err)
	}
	if !registry.OrdinaryKernelRun("codex") || !registry.OrdinaryKernelRun("pi") {
		t.Fatal("invalid production ordinary Codex route")
	}
	req := domain.RunRequest{ProviderID: "codex", SessionID: "fixture", CWD: root, Prompt: "synthetic"}
	receipt, err := registry.Run(t.Context(), req, func(domain.ProviderEvent) error {
		t.Fatal("the unmanaged executable crossed the launch gate")
		return nil
	})
	var problem domain.Problem
	if !errors.As(err, &problem) || problem.Code != ordinaryCodexUnavailable.Code ||
		problem.Message != ordinaryCodexUnavailable.Message || receipt.State != domain.RunNotStarted ||
		receipt.Process != (domain.ProcessIdentity{}) {
		t.Fatalf("unbound ordinary run produced receipt %+v, %v", receipt, err)
	}
}

func TestNativeCodexInstalledLinuxOrdinaryTurn(t *testing.T) {
	path := os.Getenv("AW_NATIVE_CODEX_EXECUTABLE")
	if path == "" {
		t.Skip("AW_NATIVE_CODEX_EXECUTABLE is required for the installed CLI test")
	}
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	binding := inspectExecutable("codex", path)
	if binding == nil {
		t.Fatal("could not bind the installed Codex fixture")
	}
	binding.selection.Transport = "app-server"
	binding.selection.ExecutableIdentity = binding.identity("")
	if readiness := linuxCodexKernelReadiness(); !readiness.Ready {
		if os.Getenv("AW_REQUIRE_LINUX_SANDBOX") != "1" {
			t.Skip(readiness.Reason)
		}
		t.Fatal(readiness.Reason)
	}
	root := nativeControlFixtureDir(t)
	host, source := filepath.Join(root, "host"), filepath.Join(root, "source")
	for _, dir := range []string{host, source} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CODEX_HOME", host)
	const authToken = "sk-synthetic-linux-ordinary-codex"
	auth := []byte(`{"OPENAI_API_KEY":"` + authToken + `"}`)
	authPath := filepath.Join(host, "auth.json")
	if err := os.WriteFile(authPath, auth, 0600); err != nil {
		t.Fatal(err)
	}
	const filename, text = "fixture.txt", "synthetic member grant data"
	artifact := filepath.Join(source, filename)
	if err := os.WriteFile(artifact, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	fixture := &ordinaryLinuxMCPFixture{token: strings.Repeat("b", 64), artifact: artifact,
		identity: domain.ExecutionIdentity{Scope: domain.Scope{ProjectID: "fixture", ChannelID: "discussion"},
			MemberID: "member", SessionID: "ordinary", TurnID: "turn", Generation: 1}}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	control, err := httpapi.NewServerWithConfig(httpapi.Config{Address: listener.Addr().String(), DataDir: root}, fixture, nil)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = control.Serve(listener) }()
	t.Cleanup(func() { _ = control.Close() })

	var posts atomic.Int32
	var patchTested atomic.Bool
	model, ca := ordinaryLinuxFixtureModel(t, authToken, filename, text, &posts, &patchTested)
	defer model.Close()
	options := nativeCodexOptions{modelCA: ca, egress: func(ctx context.Context, stage string) (*nativeModelEgress, error) {
		return newScopedNativeModelEgressWithDial(ctx, stage, nativeChatGPTAndAPI, func(ctx context.Context, network, address string) (net.Conn, error) {
			if network != "tcp" || (address != "api.openai.com:443" && address != "chatgpt.com:443") {
				t.Errorf("unrecognized fixture destination %s %s", network, address)
				return nil, domain.Forbidden
			}
			return (&net.Dialer{}).DialContext(ctx, "tcp4", model.Listener.Addr().String())
		})
	}}
	req := domain.RunRequest{ProviderID: "codex", CWD: source, SessionID: fixture.identity.SessionID,
		Prompt: "Complete the synthetic member-tool fixture", Model: codexClassicTestModel,
		ClaimToken: fixture.token, MCPToken: fixture.token, MCPURL: "http://" + listener.Addr().String() + domain.MemberMCPPath,
		OrdinaryKernel: true}
	for turn := range 2 {
		stage, err := os.MkdirTemp(root, "turn-")
		if err != nil {
			t.Fatal(err)
		}
		receipt := runLinuxOrdinaryFixtureTurn(t, ctx, binding, stage, req, options)
		if turn == 1 && receipt.NativeSessionID != req.NativeSessionID {
			t.Fatal("a fresh app-server did not reopen the same native thread")
		}
		req.NativeSessionID = receipt.NativeSessionID
	}
	expectedPosts := int32(3)
	if patchTested.Load() {
		expectedPosts = 4
	}
	if posts.Load() != expectedPosts || fixture.calls.Load() != 1 || fixture.observed.Load() < 2 {
		t.Fatalf("model posts=%d (expected %d) MCP calls=%d MCP observations=%d", posts.Load(), expectedPosts, fixture.calls.Load(), fixture.observed.Load())
	}
	if _, err := os.Stat(filepath.Join(source, "denied.txt")); !os.IsNotExist(err) {
		t.Fatalf("denied apply_patch wrote into source: %v", err)
	}
	if got, err := os.ReadFile(authPath); err != nil || !bytes.Equal(got, auth) {
		t.Fatalf("original fixture credentials changed: %v", err)
	}
	if got, err := os.ReadFile(artifact); err != nil || string(got) != text {
		t.Fatalf("original fixture artifact changed: %v", err)
	}
}

func runLinuxOrdinaryFixtureTurn(t *testing.T, ctx context.Context, binding *executableBinding, stage string, req domain.RunRequest, options nativeCodexOptions) domain.ExecutionReceipt {
	t.Helper()
	launch, err := prepareLinuxOrdinaryCodex(ctx, binding, stage, req, options)
	if err != nil {
		t.Fatal(err)
	}
	var stopped bool
	defer func() {
		if err := launch.close(stopped); err != nil {
			t.Error(err)
		}
	}()
	if launch.command.Dir == req.CWD {
		t.Fatal("the requested project became the sandbox workspace")
	}
	req.CWD = launch.command.Dir
	var diagnostics bytes.Buffer
	launch.command.Stderr = &diagnostics
	var bound domain.ProcessIdentity
	w, err := startWire(ctx, launch.command, func(e domain.ProviderEvent) error {
		if e.Process == nil || !launch.current() {
			return executableChanged
		}
		bound = *e.Process
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	protocol := codexProtocol{w: w}
	receipt := domain.ExecutionReceipt{State: domain.RunNotStarted}
	runErr := runCodex(&protocol, req, &receipt, nil, false, false)
	exit, gone, terminalErr := w.finish(nil)
	stopped = gone && w.identity == bound && errors.Is(syscall.Kill(-bound.PGID, 0), syscall.ESRCH)
	if runErr != nil || terminalErr != nil || !stopped || receipt.State != domain.RunSucceeded ||
		receipt.Text != ordinaryFixtureReply {
		t.Fatalf("Codex exit=%d stopped=%t receipt=%s, run=%v terminal=%v\n%s",
			exit, stopped, receipt.State, runErr, terminalErr, diagnostics.String())
	}
	return receipt
}

type ordinaryLinuxMCPFixture struct {
	domain.Service
	token, artifact string
	identity        domain.ExecutionIdentity
	observed, calls atomic.Int32
}

func (f *ordinaryLinuxMCPFixture) AuthenticateMember(_ context.Context, token string) (domain.ExecutionIdentity, error) {
	if token != f.token {
		return domain.ExecutionIdentity{}, domain.Unauthorized
	}
	return f.identity, nil
}

func (f *ordinaryLinuxMCPFixture) ObserveMCP(_ context.Context, identity domain.ExecutionIdentity) {
	if identity == f.identity {
		f.observed.Add(1)
	}
}

func (f *ordinaryLinuxMCPFixture) CallMemberTool(_ context.Context, identity domain.ExecutionIdentity, call domain.MemberCall) (any, error) {
	input, ok := call.Input.(domain.ToolReadWorkspaceFileInput)
	if identity != f.identity || call.Name != domain.ToolReadWorkspaceFile || !ok ||
		input.Path != filepath.Base(f.artifact) || input.ReadGrantID != "fixture-grant" {
		return nil, domain.Forbidden
	}
	body, err := os.ReadFile(f.artifact)
	if err != nil {
		return nil, err
	}
	f.calls.Add(1)
	value := string(body)
	return domain.ToolReadWorkspaceFileResult{Path: input.Path, Text: &value}, nil
}

func ordinaryLinuxFixtureModel(t *testing.T, token, filename, text string, posts *atomic.Int32, patchTested *atomic.Bool) (*httptest.Server, []byte) {
	t.Helper()
	cert, ca, err := nativeControlTLSFor([]string{"api.openai.com", "chatgpt.com"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var readName, readNamespace string
	var testedPatch bool
	model := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			if strings.HasSuffix(r.URL.Path, "/responses") {
				w.WriteHeader(http.StatusUpgradeRequired)
				return
			}
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("unexpected synthetic model request")
			http.Error(w, "unexpected synthetic model request", http.StatusBadRequest)
			return
		}
		var request struct {
			Tools []struct {
				Type, Name string
				Tools      []struct{ Type, Name string }
			}
			Input json.RawMessage
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&request); err != nil {
			t.Error(err)
			http.Error(w, "invalid synthetic model request", http.StatusBadRequest)
			return
		}
		step := posts.Add(1)
		item := map[string]any{"type": "message", "role": "assistant", "id": "linux-ordinary-final",
			"content": []any{map[string]string{"type": "output_text", "text": ordinaryFixtureReply}}}
		switch step {
		case 1:
			var name, namespace string
			hasApplyPatch := false
			for _, tool := range request.Tools {
				if tool.Name == "exec_command" || tool.Name == "exec" {
					t.Errorf("a shell or code-mode execution tool %q reached the ordinary model", tool.Name)
				}
				if tool.Name == "apply_patch" {
					hasApplyPatch = true
				}
				if tool.Type == "function" && strings.HasSuffix(tool.Name, "__read_workspace_file") {
					name, namespace = tool.Name, ""
				}
				for _, nested := range tool.Tools {
					if nested.Type == "function" && nested.Name == "read_workspace_file" {
						name, namespace = nested.Name, tool.Name
					}
				}
			}
			if name == "" {
				t.Error("the ordinary model did not receive the authorized MCP tool")
				http.Error(w, "missing fixture tool", http.StatusBadRequest)
				return
			}
			if hasApplyPatch {
				mu.Lock()
				readName, readNamespace, testedPatch = name, namespace, true
				mu.Unlock()
				patchTested.Store(true)
				item = map[string]any{
					"type":    "custom_tool_call",
					"name":    "apply_patch",
					"call_id": "fixture-patch",
					"input":   "*** Begin Patch\n*** Add File: denied.txt\n+forbidden\n*** End Patch\n",
				}
			} else {
				args, _ := json.Marshal(map[string]string{"path": filename, "read_grant_id": "fixture-grant"})
				item = map[string]any{"type": "function_call", "name": name, "call_id": "fixture-read", "arguments": string(args)}
				if namespace != "" {
					item["namespace"] = namespace
				}
			}
		case 2:
			mu.Lock()
			wasPatch, rName, rNS := testedPatch, readName, readNamespace
			mu.Unlock()
			if wasPatch {
				if !bytes.Contains(request.Input, []byte("fixture-patch")) ||
					!bytes.Contains(request.Input, []byte("No usable execution environment")) {
					t.Error("apply_patch was not refused by the ordinary environment boundary")
				}
				args, _ := json.Marshal(map[string]string{"path": filename, "read_grant_id": "fixture-grant"})
				item = map[string]any{"type": "function_call", "name": rName, "call_id": "fixture-read", "arguments": string(args)}
				if rNS != "" {
					item["namespace"] = rNS
				}
			} else if !bytes.Contains(request.Input, []byte(text)) {
				t.Error("the model did not receive the authorized tool output")
			}
		case 3:
			mu.Lock()
			wasPatch := testedPatch
			mu.Unlock()
			if wasPatch && !bytes.Contains(request.Input, []byte(text)) {
				t.Error("the model did not receive the authorized tool output")
			}
		}
		writeCodexCodeModeFixtureSSE(w, step, item)
	}))
	model.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	model.StartTLS()
	return model, ca
}
