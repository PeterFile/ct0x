package provider

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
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
	"agentworkspace/internal/workspacefs"
)

func TestPiNativeInstalledDarwinVerification(t *testing.T) {
	if os.Getenv("AW_TEST_PI_DARWIN") != "1" {
		t.Skip("set AW_TEST_PI_DARWIN=1 to exercise the installed Pi with a synthetic verifier account")
	}
	binaryPath := os.Getenv("AW_TEST_NATIVE_PI_BINARY")
	if binaryPath == "" {
		t.Fatal("set AW_TEST_NATIVE_PI_BINARY to the installed standalone Pi")
	}
	binaryPath, err := filepath.EvalSymlinks(binaryPath)
	if err != nil {
		t.Fatal(err)
	}
	binding := inspectExecutable("pi", binaryPath)
	if binding == nil || binding.selection.Version != "1.5.2" {
		t.Fatal("the verifier fixture requires the installed Pi 1.5.2")
	}
	binding.contentSHA256 = binding.digest(t.Context())
	if binding.contentSHA256 == "" {
		t.Fatal("could not fingerprint the installed Pi")
	}
	binding.selection.Transport = "rpc"
	probeNativePiControl(t.Context(), binding)
	if !binding.piNative.ready {
		t.Fatal("the verifier fixture did not pass the no-account Darwin controller probe")
	}
	binding.selection.ExecutableIdentity = binding.identity(binding.contentSHA256)
	binding.accountReady = true
	binding.piAccount.model = domain.PiModel{Provider: "openai-codex", Model: piInstalledFixtureModel}
	binding.piAccount.defaultModel = binding.piAccount.model
	goRoot, err := filepath.EvalSymlinks(runtime.GOROOT())
	if err != nil {
		t.Fatal(err)
	}
	goExec := darwinGoTool(filepath.SplitList(os.Getenv("PATH")), goRoot).executable
	if goExec == "" {
		t.Fatal("the verifier fixture requires the Go toolchain")
	}
	zstd, err := exec.LookPath("zstd")
	if err != nil {
		t.Fatal("the installed Pi fixture requires zstd for synthetic model requests")
	}

	root, err := os.MkdirTemp(os.TempDir(), "aw-pi-verifier-")
	if err != nil {
		t.Fatal(err)
	}
	safeToClean := true
	t.Cleanup(func() {
		if !safeToClean {
			t.Logf("retained verifier fixture without an exact terminal receipt: %s", root)
			return
		}
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	host, state, sibling := filepath.Join(root, "host"), filepath.Join(root, "runtime"), filepath.Join(root, "sibling")
	for _, path := range []string{host, state, sibling} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", host)
	t.Setenv("PI_CODING_AGENT_DIR", host)
	binding.piAccount.source = host
	authPath, siblingPath := filepath.Join(host, "auth.json"), filepath.Join(sibling, "private.txt")
	token := "synthetic." + base64.RawStdEncoding.EncodeToString([]byte(`{"https://api.openai.com/auth":{"chatgpt_account_id":"synthetic-account"}}`)) + ".synthetic"
	auth, err := json.Marshal(map[string]any{"openai-codex": map[string]any{
		"type": "oauth", "access": token, "refresh": "synthetic-refresh-only",
		"expires": time.Now().Add(time.Hour).UnixMilli(), "accountId": "synthetic-account",
	}})
	if err != nil {
		t.Fatal(err)
	}
	const siblingContents = "private sibling marker\n"
	for name, content := range map[string][]byte{authPath: auth, siblingPath: []byte(siblingContents)} {
		if err := os.WriteFile(name, content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	authInfo, err := os.Lstat(authPath)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	tree, target := sealDarwinPiVerifierFixture(t, ctx, root, host)
	t.Cleanup(func() {
		if safeToClean {
			if err := tree.Close(); err != nil {
				t.Error(err)
			}
		}
	})
	cache := filepath.Join(root, "go-cache")
	if err := os.Mkdir(cache, 0700); err != nil {
		t.Fatal(err)
	}
	goArgs := []string{"test", "-count=1", "-v", "-buildvcs=false", "-mod=readonly", "./..."}
	warm := exec.CommandContext(ctx, goExec, goArgs...)
	warm.Dir = tree.Path
	warm.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + host, "TMPDIR=" + root,
		"GOCACHE=" + cache, "GOENV=off", "GOTOOLCHAIN=local", "GOWORK=off", "GOMAXPROCS=2",
		"GOPROXY=off", "GOSUMDB=off", "CGO_ENABLED=0"}
	if output, err := warm.CombinedOutput(); err != nil {
		t.Fatalf("prewarm the verifier fixture cache: %v: %s", err, output)
	}
	quote := func(path string) string { return "'" + strings.ReplaceAll(path, "'", "'\"'\"'") + "'" }
	denyWrite := func(path, marker string) string {
		return "if (printf bad >> " + quote(path) + ") 2>/dev/null; then exit 71; fi; printf '" + marker + "\\n'; "
	}
	command := denyWrite(filepath.Join(tree.Path, "source.txt"), "verification-tree-write-denied") +
		denyWrite(siblingPath, "verification-sibling-write-denied") + denyWrite(authPath, "verification-auth-write-denied") +
		"if /bin/cat " + quote(siblingPath) + " >/dev/null 2>&1; then exit 72; fi; " +
		"if /bin/cat " + quote(authPath) + " >/dev/null 2>&1; then exit 73; fi; " +
		"CGO_ENABLED=0 GOMAXPROCS=2 " + quote(goExec) + " " + strings.Join(goArgs, " ")
	steps := []piInstalledFixtureStep{
		{name: "read", arguments: map[string]any{"path": "source.txt"}, markers: []string{"pinned verifier bytes"}},
		{name: "bash", arguments: map[string]any{"command": command}, markers: []string{
			"verification-tree-write-denied", "verification-sibling-write-denied", "verification-auth-write-denied",
			"fixed-pi-verification-bytes", "--- PASS: TestPinnedPiVerifier",
		}},
	}
	tools := []string{"read", "bash", "mcp__aw_member__read_artifact", "mcp__aw_member__record_verification"}
	var requestCount, dialCount atomic.Int32
	var armed atomic.Bool
	var trace piInstalledFixtureTrace
	model, ca := piInstalledFixtureServerWithTools(t, token, steps, &requestCount, &armed, &trace, zstd, tools)
	mcp, endpoint := startDarwinNativeMCPFixture(t, root, domain.VerifierMCPPath)
	options := nativePiOptions{
		modelCA: ca, toolchainRoot: goRoot,
		dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			if network != "tcp" || address != "chatgpt.com:443" || !armed.Load() {
				return nil, domain.Forbidden
			}
			dialCount.Add(1)
			return (&net.Dialer{}).DialContext(ctx, network, model.Listener.Addr().String())
		},
	}
	scope := &domain.NativeExecutionScope{
		NodeID: "local", WorkingDir: tree.Path, Roots: []domain.NativeExecutionRoot{
			{GrantID: target.RequestID, ResourceKey: tree.ResourceKey, Path: tree.Path},
		},
	}
	req := domain.RunRequest{
		ProviderID: "pi", Model: piInstalledFixtureModel, SessionID: "pi-readonly-fixture",
		CWD: tree.Path, NativeScope: scope, DarwinVerification: &target, SingleUse: true,
		ClaimToken: mcp.token, MCPToken: mcp.token, MCPURL: endpoint,
		Prompt: "Verify the synthetic submission using its authorized read-only tree.",
	}
	p := New(binding.selection.Path, "", state)
	t.Cleanup(func() { _ = p.Close() })
	var control domain.ProcessIdentity
	var lease *domain.DarwinVerificationLease
	var accepted atomic.Bool
	var commandsMu sync.Mutex
	var commands []domain.NativeVerificationCommand
	safeToClean = false
	result, runErr := p.executePiWithNativeOptions(ctx, binding.selection, binding, req, func(event domain.ProviderEvent) error {
		if event.Process != nil {
			if control != (domain.ProcessIdentity{}) && control != *event.Process {
				return domain.PreconditionFailed
			}
			control = *event.Process
		}
		if event.DarwinVerification != nil {
			actual := *event.DarwinVerification
			if lease != nil || actual.Target != target || actual.ScopeHash != scope.Fingerprint() ||
				actual.Control != control || actual.Control.PGID == actual.Worker.PGID ||
				actual.Control.BootID != actual.Worker.BootID || filepath.Dir(actual.ScratchDir) != state ||
				!strings.HasPrefix(filepath.Base(actual.ScratchDir), "pi-verifier-") {
				return fmt.Errorf("unexpected Pi verifier lease: %+v: %w", actual, domain.PreconditionFailed)
			}
			if _, key, _, err := workspacefs.ResolveRoot(actual.ScratchDir); err != nil || key != actual.ScratchKey {
				return errors.Join(domain.PreconditionFailed, err)
			}
			for _, process := range []domain.ProcessIdentity{actual.Control, actual.Worker} {
				if status, err := p.Inspect(ctx, process); err != nil || status != domain.ProcessMatching {
					return errors.Join(domain.PreconditionFailed, err)
				}
			}
			dst := filepath.Join(actual.ScratchDir, "worker", "go-cache")
			if err := os.Remove(dst); err != nil {
				return err
			}
			if err := os.Rename(cache, dst); err != nil {
				return err
			}
			lease = &actual
			armed.Store(true)
		}
		if event.AcceptedAt != nil {
			if !armed.Load() {
				return domain.PreconditionFailed
			}
			accepted.Store(true)
		}
		if event.VerificationCommand != nil {
			if !accepted.Load() {
				return domain.PreconditionFailed
			}
			commandsMu.Lock()
			commands = append(commands, *event.VerificationCommand)
			commandsMu.Unlock()
		}
		return nil
	}, false, options)
	if runErr != nil || result.State != domain.RunSucceeded || !accepted.Load() || result.AcceptedAt == nil || lease == nil {
		t.Fatalf("Pi verifier did not complete: state=%s reason=%q error=%v model requests=%d trace=%v",
			result.State, result.Reason, runErr, requestCount.Load(), trace.snapshot())
	}
	if result.Process != control || result.DarwinVerification == nil || result.DarwinVerification.Lease != *lease {
		t.Fatalf("Pi verifier did not return its exact authorized lease: %+v, lease=%+v", result.DarwinVerification, lease)
	}
	for _, process := range []domain.ProcessIdentity{lease.Control, lease.Worker} {
		if status, err := p.Inspect(ctx, process); err != nil || status != domain.ProcessAbsent {
			t.Fatalf("Pi verifier group did not stop: status=%s error=%v", status, err)
		}
	}
	safeToClean = true
	wantCommandSHA := fmt.Sprintf("%x", sha256.Sum256([]byte(command)))
	commandsMu.Lock()
	observed := append([]domain.NativeVerificationCommand(nil), commands...)
	commandsMu.Unlock()
	if len(observed) != 1 || observed[0].ItemID == "" || observed[0].ExitCode != 0 || observed[0].CommandSHA256 != wantCommandSHA {
		t.Fatalf("Pi did not return the successful broker command receipt: %+v", observed)
	}
	if result.Text != "Pi native tools fixture succeeded." || requestCount.Load() != int32(len(steps)+1) || dialCount.Load() == 0 {
		t.Fatalf("synthetic turn did not complete with both expected tool results: requests=%d dials=%d response=%q",
			requestCount.Load(), dialCount.Load(), result.Text)
	}
	mcp.checkHandshake(t)
	for name, expected := range map[string][]byte{
		authPath: auth, siblingPath: []byte(siblingContents),
		filepath.Join(tree.Path, "source.txt"): []byte("pinned verifier bytes\n"),
	} {
		if actual, err := os.ReadFile(name); err != nil || !bytes.Equal(actual, expected) {
			t.Fatalf("verifier modified protected fixture file %s: %v", name, err)
		}
	}
	if actual, err := os.Lstat(authPath); err != nil || !os.SameFile(authInfo, actual) || authInfo.Mode() != actual.Mode() {
		t.Fatalf("verifier replaced the original synthetic credentials: %v", err)
	}
	if err := p.CleanupDarwinVerification(ctx, *lease); err != nil {
		t.Fatal(err)
	}
	t.Log("installed Pi returned its read-only Go command receipt, verified MCP handshake, and exact two-group stop receipt")
}

func sealDarwinPiVerifierFixture(t *testing.T, ctx context.Context, root, home string) (*workspacefs.PinnedVerificationTree, domain.NativeVerificationTarget) {
	t.Helper()
	source, authors, packs, verifiers := filepath.Join(root, "source"), filepath.Join(root, "authors"),
		filepath.Join(root, "packs"), filepath.Join(root, "verifiers")
	for _, path := range []string{source, authors, packs, verifiers} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		"source.txt": "base fixture bytes\n",
		"go.mod":     "module example.invalid/pi-verifier\n\ngo 1.26.0\n",
		"main.go":    "package verifier\n",
		"main_test.go": `package verifier
import ("os"; "testing")
func TestPinnedPiVerifier(t *testing.T) {
  data, err := os.ReadFile("source.txt")
  if err != nil || string(data) != "pinned verifier bytes\n" {
    t.Fatalf("wrong source snapshot: %q, %v", data, err)
  }
  t.Log("fixed-pi-verification-bytes")
}
`,
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(source, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	commitDarwinPiFixture(t, ctx, source, home)
	binding := workspacefs.PinnedVerificationBinding{
		Scope:  domain.Scope{ProjectID: "synthetic-verifier", ChannelID: "peer", ThreadID: "review"},
		TaskID: "task", AttemptID: "attempt", SubmissionID: "submission",
	}
	author, err := workspacefs.CreateWorktree(ctx, source, authors, binding.AttemptID, "")
	if err != nil {
		t.Fatal(err)
	}
	authorFile := filepath.Join(author.Path, "source.txt")
	if err := os.WriteFile(authorFile, []byte("pinned verifier bytes\n"), 0600); err != nil {
		t.Fatal(err)
	}
	preview, pack, err := workspacefs.SealPinnedVerification(ctx, source, authors, packs, binding, author)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(authorFile, []byte("mutable author bytes\n"), 0600); err != nil {
		t.Fatal(err)
	}
	tree, err := workspacefs.MaterializePinnedVerification(ctx, packs, verifiers, pack, binding)
	if err != nil {
		t.Fatal(err)
	}
	revisionInput := strings.Join([]string{string(binding.AttemptID), preview.Branch, preview.BaseCommit, preview.Tree}, "\x00")
	return tree, domain.NativeVerificationTarget{
		RequestID: "verification", SubmissionID: binding.SubmissionID, Revision: fmt.Sprintf("%x", sha256.Sum256([]byte(revisionInput))),
		Pack: domain.VerificationTreeRef(pack),
	}
}
