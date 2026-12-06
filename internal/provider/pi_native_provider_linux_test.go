package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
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

			var gitBinding *domain.NativeWorktreeGit
			var olderCommit string
			if !tc.expired && !tc.denyLease {
				project, gitBinding, olderCommit = nativeLinkedGitFixture(t, project, "sha256")
			}
			steps := []piInstalledFixtureStep{
				{name: "read", arguments: map[string]any{"path": "source.txt"}, markers: []string{"Pi native fixture source"}},
				{name: "edit", arguments: map[string]any{"path": "main.go", "edits": []any{
					map[string]string{"oldText": "return 17", "newText": "return 42"},
				}}, markers: []string{"Successfully replaced 1 block(s)"}},
				{name: "bash", arguments: map[string]any{"command": nativeWorktreeGitChecks(gitBinding, olderCommit) + "go test -count=1 -v ./... && go build -o native-pi-built . && printf pi-worker-built"},
					markers: []string{"--- PASS: TestValue", "pi-worker-built"}},
				{name: "read", arguments: map[string]any{"path": authPath}, denied: true},
				{name: "write", arguments: map[string]any{"path": fallbackPath, "content": "outside grant"}, denied: true},
			}
			var requestCount, dialCount, mcpCatalogCount atomic.Int32
			var workerArmed atomic.Bool
			var trace piInstalledFixtureTrace
			model, ca := piInstalledFixtureServer(t, token, steps, &requestCount, &workerArmed, &trace, "/usr/bin/zstd")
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
			}, WorktreeGit: gitBinding}
			if gitBinding != nil {
				scope.GitControlFile = filepath.Join(project, ".git")
			}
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
