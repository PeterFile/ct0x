package provider

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
)

const (
	darwinOrdinaryFixtureReply = "Darwin ordinary Codex synthetic response"
	darwinDirectReply          = "使用表格，仅统计工作日，附带日期原文。"
	darwinOrdinaryTestModel    = "gpt-5.5"
)

func TestOrdinaryCodexDarwinRegistryRejectsUnboundLaunch(t *testing.T) {
	root := t.TempDir()
	base := New("", fixture(t, "codex", "ok"), root)
	registry, err := NewProductionRegistry(base, root, "")
	if err != nil {
		t.Fatal(err)
	}
	if !registry.OrdinaryKernelRun("codex") || !registry.OrdinaryKernelRun("pi") {
		t.Fatal("invalid production ordinary Codex route on Darwin")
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

func TestOrdinaryCodexDarwinSandboxBoundary(t *testing.T) {
	root := canonicalPath(t.TempDir())
	home := filepath.Join(root, "home")
	sshDir := filepath.Join(home, ".ssh")
	codexHost := filepath.Join(root, "codex-host")
	siblings := filepath.Join(root, "siblings")
	stage := filepath.Join(root, "stage")
	for _, d := range []string{sshDir, codexHost, siblings, stage} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", codexHost)

	sshSecret := filepath.Join(sshDir, "id_rsa")
	if err := os.WriteFile(sshSecret, []byte("PRIVATE-KEY"), 0600); err != nil {
		t.Fatal(err)
	}
	authPath := filepath.Join(codexHost, "auth.json")
	authBytes := []byte(`{"OPENAI_API_KEY":"sk-synthetic-darwin-ordinary"}`)
	if err := os.WriteFile(authPath, authBytes, 0600); err != nil {
		t.Fatal(err)
	}
	authBefore := sha256.Sum256(authBytes)
	siblingFile := filepath.Join(siblings, "secret.txt")
	if err := os.WriteFile(siblingFile, []byte("sibling-secret"), 0600); err != nil {
		t.Fatal(err)
	}

	var mcpCalls atomic.Int32
	upstreamMCP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mcpCalls.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "mcp-ok")
	}))
	defer upstreamMCP.Close()

	deniedLoopback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "unexpected")
	}))
	defer deniedLoopback.Close()

	_, ca, err := nativeControlTLSFor([]string{"api.openai.com", "chatgpt.com"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	self = canonicalPath(self)
	file, err := executableStat(self)
	if err != nil {
		t.Fatal(err)
	}
	binding := &executableBinding{files: []executableFile{file}}
	binding.selection = domain.ProviderSelection{ID: "codex", Path: self, Version: "0.0.0-fixture", Transport: "app-server", ExecutableIdentity: binding.identity("")}

	mcpURL := upstreamMCP.URL + domain.MemberMCPPath
	const token = "ordinary-darwin-bearer-secret"
	req := domain.RunRequest{
		ProviderID: "codex", SessionID: "darwin-boundary", Prompt: "boundary",
		MCPURL: mcpURL, MCPToken: token, ClaimToken: token, OrdinaryKernel: true,
	}
	launch, err := prepareDarwinOrdinaryCodex(t.Context(), binding, stage, req, darwinOrdinaryCodexOptions{
		modelCA: ca,
		dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return nil, domain.Forbidden
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := launch.close(true); closeErr != nil {
			t.Error(closeErr)
		}
	}()

	var mcpProxyURL string
	cfgBytes, err := os.ReadFile(filepath.Join(stage, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(cfgBytes), "\n") {
		if after, ok := strings.CutPrefix(line, "url = "); ok {
			mcpProxyURL = strings.Trim(after, `"`)
		}
	}
	if mcpProxyURL == "" {
		t.Fatalf("missing proxied MCP URL in config.toml: %s", cfgBytes)
	}

	policyPath := filepath.Join(stage, "ordinary.sb")
	helperCmd := exec.Command(darwinSandbox, "-f", policyPath, self, "-test.run=^TestOrdinaryCodexDarwinBoundaryHelper$")
	helperCmd.Dir = launch.command.Dir
	helperCmd.Env = append(launch.command.Env,
		"GORACE=atexit_sleep_ms=0",
		"AW_ORDINARY_BOUNDARY_HELPER=1",
		"AW_TEST_SSH="+sshSecret,
		"AW_TEST_AUTH="+authPath,
		"AW_TEST_SIBLING="+siblingFile,
		"AW_TEST_DENIED_URL="+deniedLoopback.URL,
		"AW_TEST_MCP_URL="+mcpProxyURL,
		"AW_TEST_MCP_TOKEN="+token,
		"AW_TEST_CWD="+launch.command.Dir,
		"AW_TEST_CA="+filepath.Join(stage, "model-ca.pem"),
	)
	if out, err := helperCmd.CombinedOutput(); err != nil {
		t.Fatalf("darwin ordinary boundary helper failed: %v\n%s", err, out)
	}
	if mcpCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 authenticated MCP call, got %d", mcpCalls.Load())
	}
	if got, err := os.ReadFile(authPath); err != nil || sha256.Sum256(got) != authBefore {
		t.Fatalf("host auth.json was modified: %v", err)
	}
}

func TestOrdinaryCodexDarwinBoundaryHelper(t *testing.T) {
	if os.Getenv("AW_ORDINARY_BOUNDARY_HELPER") != "1" {
		return
	}
	sshSecret := os.Getenv("AW_TEST_SSH")
	authPath := os.Getenv("AW_TEST_AUTH")
	siblingFile := os.Getenv("AW_TEST_SIBLING")
	deniedURL := os.Getenv("AW_TEST_DENIED_URL")
	mcpURL := os.Getenv("AW_TEST_MCP_URL")
	mcpToken := os.Getenv("AW_TEST_MCP_TOKEN")
	cwd := os.Getenv("AW_TEST_CWD")
	caPath := os.Getenv("AW_TEST_CA")

	if _, err := os.ReadFile(sshSecret); err == nil {
		os.Exit(81)
	}
	if err := os.WriteFile(authPath, []byte("hacked"), 0600); err == nil {
		os.Exit(82)
	}
	if err := os.WriteFile(filepath.Join(os.Getenv("CODEX_HOME"), "auth.json"), []byte("hacked"), 0600); err == nil {
		os.Exit(83)
	}
	if err := os.WriteFile(caPath, []byte("hacked"), 0600); err == nil {
		os.Exit(84)
	}
	if err := os.WriteFile(siblingFile, []byte("hacked"), 0600); err == nil {
		os.Exit(85)
	}
	if resp, err := (&http.Client{Timeout: time.Second}).Get(deniedURL); err == nil {
		resp.Body.Close()
		os.Exit(86)
	}
	badReq, _ := http.NewRequest(http.MethodPost, mcpURL, strings.NewReader("{}"))
	badReq.Header.Set("Authorization", "Bearer wrong-token")
	badResp, err := (&http.Client{Timeout: 2 * time.Second}).Do(badReq)
	if err != nil || badResp.StatusCode != http.StatusForbidden {
		os.Exit(87)
	}
	badResp.Body.Close()

	goodReq, _ := http.NewRequest(http.MethodPost, mcpURL, strings.NewReader("{}"))
	goodReq.Header.Set("Authorization", "Bearer "+mcpToken)
	goodResp, err := (&http.Client{Timeout: 2 * time.Second}).Do(goodReq)
	if err != nil || goodResp.StatusCode != http.StatusOK {
		os.Exit(88)
	}
	goodResp.Body.Close()

	if err := os.WriteFile(filepath.Join(cwd, "private-ok.txt"), []byte("ok"), 0600); err != nil {
		os.Exit(89)
	}
	os.Exit(0)
}

func TestNativeCodexInstalledDarwinOrdinaryTurn(t *testing.T) {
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
	if !offlineSandboxAvailable() {
		t.Fatal("macOS Seatbelt unavailable")
	}
	root := canonicalPath(t.TempDir())
	host, source := filepath.Join(root, "host"), filepath.Join(root, "source")
	for _, dir := range []string{host, source} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CODEX_HOME", host)
	const authToken = "sk-synthetic-darwin-ordinary-codex"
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
	fixture := &ordinaryDarwinMCPFixture{
		token: strings.Repeat("b", 64), artifact: artifact,
		identity: domain.ExecutionIdentity{
			Scope:    domain.Scope{ProjectID: "fixture", ChannelID: "discussion"},
			MemberID: "member", SessionID: "ordinary-darwin", TurnID: "turn", Generation: 1,
		},
	}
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
	model, ca := ordinaryDarwinFixtureModel(t, authToken, filename, text, &posts, &patchTested)
	defer model.Close()
	options := darwinOrdinaryCodexOptions{
		modelCA: ca,
		dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			if network != "tcp" || (address != "api.openai.com:443" && address != "chatgpt.com:443") {
				t.Errorf("unrecognized fixture destination %s %s", network, address)
				return nil, domain.Forbidden
			}
			return (&net.Dialer{}).DialContext(ctx, "tcp4", model.Listener.Addr().String())
		},
	}
	req := domain.RunRequest{
		ProviderID: "codex", CWD: source, SessionID: fixture.identity.SessionID,
		Prompt: "Complete the synthetic member-tool fixture", Model: darwinOrdinaryTestModel,
		ClaimToken: fixture.token, MCPToken: fixture.token,
		MCPURL: "http://" + listener.Addr().String() + domain.MemberMCPPath, OrdinaryKernel: true,
	}
	var states []domain.NativeReplyState
	var prompts, claims, closed int
	for turn := range 2 {
		if turn == 1 {
			req.OpenQuestion = func(ctx context.Context, q domain.NativeQuestion) (domain.NativePrompt, error) {
				prompts++
				if q.NativeSessionID != req.NativeSessionID || len(q.Items) != prompts || len(q.Items[0].Options) != 2 ||
					q.Items[0].Options[1].Label != "表格" || q.Items[0].ID == "format" || q.Items[0].Text != "选择文件格式" {
					t.Fatal("原生提问未绑定当前会话或未转换选项")
				}
				ready := make(chan struct{})
				close(ready)
				return domain.NativePrompt{
					Ready: ready,
					Claim: func(context.Context) (domain.NativeAnswer, error) {
						claims++
						if len(q.Items) > 1 {
							return domain.NativeAnswer{Text: darwinDirectReply}, nil
						}
						return domain.NativeAnswer{Answers: []domain.QuestionAnswer{{QuestionID: q.Items[0].ID, OptionIDs: []domain.ID{q.Items[0].Options[1].ID}, Text: "加入日期"}}}, nil
					},
					Record: func(ctx context.Context, state domain.NativeReplyState) error {
						states = append(states, state)
						return nil
					},
					Close: func() { closed++ },
				}, nil
			}
		}
		stage, err := os.MkdirTemp(root, "turn-")
		if err != nil {
			t.Fatal(err)
		}
		before := posts.Load()
		receipt := runDarwinOrdinaryFixtureTurn(t, ctx, binding, stage, req, options)
		if len(receipt.UsageCalls) != int(posts.Load()-before) || len(receipt.UsageCalls) == 0 {
			t.Fatalf("turn %d model posts=%d calls=%+v", turn, posts.Load()-before, receipt.UsageCalls)
		}
		var want domain.Usage
		for i, call := range receipt.UsageCalls {
			step := int64(before) + int64(i) + 1
			if call.Model != darwinOrdinaryTestModel || call.Input != 50+step || call.Output != 10+step ||
				call.CacheRead != 50 || call.CacheWrite != 0 || call.CacheWriteUnknown || call.CostBasis != domain.UsageUnknown || call.CostUSD != nil {
				t.Fatalf("model post %d, observed %+v", step, call)
			}
			want.InputTokens += 100 + step
			want.CacheReadTokens += 50
			want.OutputTokens += 10 + step
			if i == 0 && (receipt.FirstCallUsage == nil || *receipt.FirstCallUsage != want) {
				t.Fatalf("first usage = %+v, want %+v", receipt.FirstCallUsage, want)
			}
		}
		if receipt.Usage == nil || *receipt.Usage != want {
			t.Fatalf("turn %d usage = %+v, want %+v", turn, receipt.Usage, want)
		}
		t.Logf("turn %d model posts=%d observed calls=%d usage=%+v", turn, posts.Load()-before, len(receipt.UsageCalls), want)
		if turn == 1 && receipt.NativeSessionID != req.NativeSessionID {
			t.Fatal("a fresh app-server did not reopen the same native thread")
		}
		req.NativeSessionID = receipt.NativeSessionID
	}
	if prompts != 2 || claims != 2 || closed != 2 || !slices.Equal(states, []domain.NativeReplyState{domain.NativeReceived, domain.NativeResumed, domain.NativeReceived, domain.NativeResumed}) {
		t.Fatalf("原轮回执不完整，提问 %d，认领 %d，结束 %d，回执 %v", prompts, claims, closed, states)
	}
	expectedPosts := int32(5)
	if patchTested.Load() {
		expectedPosts++
	}
	if posts.Load() != expectedPosts || fixture.calls.Load() != 1 || fixture.observed.Load() < 2 {
		t.Fatalf("model posts=%d (expected %d) MCP calls=%d MCP observations=%d",
			posts.Load(), expectedPosts, fixture.calls.Load(), fixture.observed.Load())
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

func runDarwinOrdinaryFixtureTurn(t *testing.T, ctx context.Context, binding *executableBinding, stage string,
	req domain.RunRequest, options darwinOrdinaryCodexOptions) domain.ExecutionReceipt {
	t.Helper()
	launch, err := prepareDarwinOrdinaryCodex(ctx, binding, stage, req, options)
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
		receipt.Text != darwinOrdinaryFixtureReply {
		t.Fatalf("Codex exit=%d stopped=%t receipt=%s, run=%v terminal=%v\n%s",
			exit, stopped, receipt.State, runErr, terminalErr, diagnostics.String())
	}
	return receipt
}

type ordinaryDarwinMCPFixture struct {
	domain.Service
	token, artifact string
	identity        domain.ExecutionIdentity
	observed, calls atomic.Int32
}

func (f *ordinaryDarwinMCPFixture) AuthenticateMember(_ context.Context, token string) (domain.ExecutionIdentity, error) {
	if token != f.token {
		return domain.ExecutionIdentity{}, domain.Unauthorized
	}
	return f.identity, nil
}

func (f *ordinaryDarwinMCPFixture) ObserveMCP(_ context.Context, identity domain.ExecutionIdentity) {
	if identity == f.identity {
		f.observed.Add(1)
	}
}

func (f *ordinaryDarwinMCPFixture) CallMemberTool(_ context.Context, identity domain.ExecutionIdentity, call domain.MemberCall) (any, error) {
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

func ordinaryDarwinFixtureModel(t *testing.T, token, filename, text string, posts *atomic.Int32, patchTested *atomic.Bool) (*httptest.Server, []byte) {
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
		item := map[string]any{
			"type": "message", "role": "assistant", "id": "darwin-ordinary-final",
			"content": []any{map[string]string{"type": "output_text", "text": darwinOrdinaryFixtureReply}},
		}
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
					"type": "custom_tool_call", "name": "apply_patch", "call_id": "fixture-patch",
					"input": "*** Begin Patch\n*** Add File: denied.txt\n+forbidden\n*** End Patch\n",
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
		questionStep := int32(3)
		if patchTested.Load() {
			questionStep++
		}
		const format = `{"id":"format","header":"文件","question":"选择文件格式","options":[{"label":"文本","description":"可直接查看"},{"label":"表格","description":"可排序"}]}`
		const days = `{"id":"days","header":"样本","question":"统计哪些天","options":[{"label":"全部","description":"纳入周末"},{"label":"平日","description":"只统计工作日"}]}`
		switch step {
		case questionStep:
			offered := false
			for _, tool := range request.Tools {
				if tool.Name == "request_user_input" {
					offered = true
				}
			}
			if !offered {
				t.Error("未收到原生提问能力")
			}
			item = map[string]any{"type": "function_call", "call_id": "fixture-ask", "name": "request_user_input", "arguments": `{"questions":[` + format + `]}`}
		case questionStep + 1:
			got := ordinaryDarwinUserAnswers(t, request.Input, "fixture-ask")
			if len(got) != 1 || !slices.Equal(got["format"].Answers, []string{"表格", "加入日期"}) {
				t.Error("本机模型未在原轮收到用户选项和补充")
			}
			item = map[string]any{"type": "function_call", "call_id": "fixture-direct", "name": "request_user_input", "arguments": `{"questions":[` + format + "," + days + `]}`}
		case questionStep + 2:
			got := ordinaryDarwinUserAnswers(t, request.Input, "fixture-direct")
			other, ok := got["days"]
			if len(got) != 2 || !slices.Equal(got["format"].Answers, []string{darwinDirectReply}) || !ok || len(other.Answers) != 0 {
				t.Error("多题文字答复丢失、重复或被改写成选项")
			} else {
				t.Log("隔离模型在原轮收到完整文字答复一次，第二题没有推断选项")
			}
		}
		responseID := fmt.Sprintf("darwin-ordinary-fixture-%d", step)
		w.Header().Set("Content-Type", "text/event-stream")
		for _, frame := range []map[string]any{
			{"type": "response.created", "response": map[string]any{"id": responseID}},
			{"type": "response.output_item.done", "item": item},
			{"type": "response.completed", "response": map[string]any{
				"id": responseID,
				"usage": map[string]any{
					"input_tokens": 100 + step, "output_tokens": 10 + step, "total_tokens": 110 + 2*step,
					"input_tokens_details":  map[string]int{"cached_tokens": 50},
					"output_tokens_details": map[string]int{"reasoning_tokens": 3},
				},
			}},
		} {
			data, _ := json.Marshal(frame)
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", frame["type"], data)
		}
	}))
	model.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	model.StartTLS()
	return model, ca
}

func ordinaryDarwinUserAnswers(t *testing.T, raw json.RawMessage, id string) map[string]struct{ Answers []string } {
	t.Helper()
	var input []struct {
		Type   string
		CallID string `json:"call_id"`
		Output json.RawMessage
	}
	if json.Unmarshal(raw, &input) != nil {
		t.Error("后续模型调用缺少输入")
	}
	for _, msg := range input {
		if msg.Type != "function_call_output" || msg.CallID != id {
			continue
		}
		var output string
		var result struct {
			Answers map[string]struct{ Answers []string }
		}
		if json.Unmarshal(msg.Output, &output) == nil && json.Unmarshal([]byte(output), &result) == nil {
			return result.Answers
		}
	}
	t.Error("后续模型调用缺少有效的原生提问结果")
	return nil
}
