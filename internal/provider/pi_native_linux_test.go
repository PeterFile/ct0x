package provider

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/localsandbox"

	"golang.org/x/sys/unix"
)

func TestPiNativeLinuxSandboxLifecycle(t *testing.T) {
	if _, err := os.Stat("/usr/bin/bwrap"); err != nil {
		if os.Getenv("AW_REQUIRE_LINUX_SANDBOX") == "1" {
			t.Fatal(err)
		}
		t.Skip("bubblewrap is not installed")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dirs := make(map[string]string)
	for _, name := range []string{"workspace", "readonly", "control", "worker"} {
		dirs[name] = filepath.Join(root, name)
		if err := os.Mkdir(dirs[name], 0700); err != nil {
			t.Fatal(err)
		}
	}
	cwd := dirs["workspace"]
	control := filepath.Join(dirs["control"], "synthetic-auth.json")
	protected := filepath.Join(dirs["readonly"], "outside.txt")
	envGuard := "test -z \"$AW_PI_NATIVE_TOKEN_FILE$AW_MEMBER_MCP_TOKEN$PI_CODING_AGENT_DIR$HTTPS_PROXY\""
	for path, data := range map[string]string{
		control:                             "synthetic-secret",
		protected:                           "read-only",
		filepath.Join(cwd, "go.mod"):        "module example.invalid/pi-worker\n\ngo 1.26.0\n",
		filepath.Join(cwd, "value_test.go"): "package fixture\nimport \"testing\"\nfunc TestValue(t *testing.T) { if 2*3 != 6 { t.Fatal(\"fixture\") } }\n",
	} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	req := domain.RunRequest{ProviderID: "pi", CWD: cwd, SessionID: "synthetic", ClaimToken: "never-sent-to-worker",
		NativeScope: &domain.NativeExecutionScope{WorkingDir: cwd, Roots: []domain.NativeExecutionRoot{
			{Path: cwd, ResourceKey: piNativeTestRootKey(t, cwd), Writable: true},
			{Path: dirs["readonly"], ResourceKey: piNativeTestRootKey(t, dirs["readonly"])},
		}}}
	ctx, cancel := context.WithTimeout(context.Background(), 110*time.Second)
	defer cancel()
	t.Setenv("AW_PI_NATIVE_TOKEN_FILE", control)
	t.Setenv("AW_MEMBER_MCP_TOKEN", "synthetic-server-capability")
	t.Setenv("PI_CODING_AGENT_DIR", dirs["control"])
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:12345")
	var armed *domain.NativeWorkerLease
	agent, err := startPiNativeTools(ctx, req, dirs["control"], localsandbox.Spec{PrivateDir: dirs["worker"],
		ToolchainRoots: []string{runtime.GOROOT()}}, os.Stderr, func(e domain.ProviderEvent) error {
		if armed != nil || e.NativeWorker == nil || e.NativeWorker.ScopeHash != req.NativeScope.Fingerprint() {
			return errPiNativeProtocol
		}
		armed = e.NativeWorker
		return nil
	})
	if err != nil {
		if agent != nil {
			_, _ = agent.Close()
		}
		if os.Getenv("AW_REQUIRE_LINUX_SANDBOX") != "1" && (armed == nil || errors.Is(err, localsandbox.ErrUnavailable)) {
			t.Skipf("Linux sandbox prerequisites unavailable: %v", err)
		}
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = agent.Close() })
	if armed == nil || armed.Worker.PID <= 1 || armed.Worker.PIDNamespace == "" || armed.Worker.NetworkNamespace == "" {
		t.Fatalf("missing kernel lease: %+v", armed)
	}
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", agent.SocketPath)
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}
	post := func(ctx context.Context, in piNativeInput, token string) *http.Response {
		t.Helper()
		data, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1"+piNativeToolPath, strings.NewReader(string(data)))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Content-Type", "application/json")
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		return response
	}
	call := func(in piNativeInput) (string, piNativeEvent) {
		t.Helper()
		reply := post(ctx, in, agent.Token)
		defer reply.Body.Close()
		if reply.StatusCode != http.StatusOK {
			t.Fatalf("got HTTP %d", reply.StatusCode)
		}
		lines := bufio.NewScanner(reply.Body)
		lines.Buffer(make([]byte, 64<<10), piNativeFrameLimit)
		var output strings.Builder
		var end piNativeEvent
		for lines.Scan() {
			var row piNativeEvent
			if err := json.Unmarshal(lines.Bytes(), &row); err != nil {
				t.Fatal(err)
			}
			if row.Kind == "chunk" {
				chunk, err := decodePiNativeData(row.Data)
				if err != nil {
					t.Fatal(err)
				}
				output.Write(chunk)
			} else if row.Kind == "end" {
				end = row
			}
		}
		if err := lines.Err(); err != nil || end.Kind != "end" {
			t.Fatalf("missing terminal event: %+v %v", end, err)
		}
		return output.String(), end
	}
	unauth := post(ctx, piNativeInput{Op: "read", Path: &control}, req.ClaimToken)
	unauth.Body.Close()
	if unauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("workspace claim was accepted by worker bridge: %d", unauth.StatusCode)
	}
	if _, denied := call(piNativeInput{Op: "read", Path: &control}); denied.Error == "" || denied.Data != "" {
		t.Fatal("worker could access synthetic host credential")
	}
	text := filepath.Join(cwd, "notes.txt")
	original := base64.StdEncoding.EncodeToString([]byte("one\n"))
	changed := base64.StdEncoding.EncodeToString([]byte("two\n"))
	for _, op := range []piNativeInput{{Op: "write", Path: &text, Data: &original}, {Op: "edit-access", Path: &text}, {Op: "write", Path: &text, Data: &changed}} {
		if _, result := call(op); result.Error != "" {
			t.Fatalf("authorized operation failed: %+v", result)
		}
	}
	if _, result := call(piNativeInput{Op: "read", Path: &text}); result.Error != "" || result.Data != changed {
		t.Fatalf("read did not observe edit: %+v", result)
	}
	if _, denied := call(piNativeInput{Op: "write", Path: &protected, Data: &changed}); denied.Error == "" {
		t.Fatal("readonly mount accepted a write")
	}
	command := envGuard + " && go test -count=1 ./... && printf pi-worker-go-test"
	if out, result := call(piNativeInput{Op: "bash", Command: &command, CWD: &cwd}); result.Exit == nil || *result.Exit != 0 || !strings.Contains(out, "pi-worker-go-test") {
		t.Fatalf("Go test inside worker failed: output=%q event=%+v", out, result)
	}
	run, stop := context.WithCancel(ctx)
	defer stop()
	long := "printf started; sleep 20; printf bad > cancelled.txt"
	response := post(run, piNativeInput{Op: "bash", Command: &long, CWD: &cwd}, agent.Token)
	defer response.Body.Close()
	scan := bufio.NewReader(response.Body)
	first, err := scan.ReadBytes('\n')
	if err != nil || !strings.Contains(string(first), `"kind":"chunk"`) {
		t.Fatalf("expected early progress, got %q %v", first, err)
	}
	stop()
	_, _ = io.Copy(io.Discard, response.Body)
	deadline := time.Now().Add(5 * time.Second)
	for agent.RequireWorker() == nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if agent.RequireWorker() == nil {
		t.Fatal("cancel left admission open")
	}
	receipt, err := agent.Close()
	if receipt == nil || !receipt.Drained || receipt.Lease != *armed || !errors.Is(err, errPiNativeInterrupted) {
		t.Fatalf("cancel receipt does not preserve both drain and interruption: %+v %v", receipt, err)
	}
	if _, err := os.Stat(filepath.Join(cwd, "cancelled.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cancelled shell continued writing: %v", err)
	}
}

func piNativeTestRootKey(t *testing.T, path string) string {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Stat(path, &st); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("workspace:%d:%d", st.Dev, st.Ino)
}

func TestPiKernelRunVerificationOnlySetForVerifierScope(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "broker")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	tools, err := newPiNativeTools(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer tools.Close()

	run := &piKernelRun{
		tools: tools,
		req: domain.RunRequest{
			CWD:    "/tmp/tree",
			MCPURL: "http://127.0.0.1:7310" + domain.MemberMCPPath,
			NativeScope: &domain.NativeExecutionScope{
				WorkingDir: "/tmp/tree",
				Roots:      []domain.NativeExecutionRoot{{Path: "/tmp/tree", Writable: false}},
			},
		},
	}
	_ = run.start(context.Background(), func(domain.ProviderEvent) error { return nil })
	if run.tools.verification != nil {
		t.Fatal("ordinary member request unexpectedly armed verification tracker")
	}
	run.req.MCPURL = "http://127.0.0.1:7310" + domain.VerifierMCPPath
	_ = run.start(context.Background(), func(domain.ProviderEvent) error { return nil })
	if run.tools.verification == nil || run.tools.verification.cwd != "/tmp/tree" {
		t.Fatalf("verifier request did not arm verification tracker: %+v", run.tools.verification)
	}
}
