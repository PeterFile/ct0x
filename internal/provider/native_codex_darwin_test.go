package provider

import (
	"context"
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
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

func darwinCodexFixtureDirectory(t *testing.T) string {
	t.Helper()
	parent := os.Getenv("AW_DARWIN_CODEX_FIXTURE_ROOT")
	if parent == "" {
		t.Skip("set AW_DARWIN_CODEX_FIXTURE_ROOT to a private directory for the macOS fixture")
	}
	directory, err := os.MkdirTemp(parent, "r-")
	if err != nil {
		t.Fatal(err)
	}
	path, err := filepath.EvalSymlinks(directory)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDarwinNativeCodexLoopbackBoundary(t *testing.T) {
	dir := darwinCodexFixtureDirectory(t)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	var permitted, forbidden atomic.Int64
	allowed := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		permitted.Add(1)
		_, _ = io.WriteString(w, "permitted-loopback")
	}))
	_ = allowed.Listener.Close()
	var err error
	allowed.Listener, err = newDarwinLoopbackListener()
	if err != nil {
		t.Fatal(err)
	}
	allowed.Start()
	defer allowed.Close()
	if bound, ok := allowed.Listener.(darwinLoopbackListener); ok {
		rival, err := net.Listen("tcp6", bound.ipv6.Addr().String())
		if err == nil {
			rival.Close()
			t.Fatal("the allowed port can also be occupied by another IPv6 service")
		}
	}
	denied := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		forbidden.Add(1)
		_, _ = io.WriteString(w, "unexpected-loopback")
	}))
	defer denied.Close()
	policy := filepath.Join(dir, "control.sbpl")
	profile := darwinNativeProfile{readTrees: []string{dir}, loopback: []string{allowed.Listener.Addr().String()}}
	env := []string{"PATH=/usr/bin:/bin", "HOME=" + dir, "TMPDIR=" + dir, "LC_ALL=C"}
	ok, err := profile.sandboxedCommand(policy, "/usr/bin/curl", dir, env,
		[]string{"-fsS", "--connect-timeout", "2", "--max-time", "3", allowed.URL})
	if err != nil {
		t.Fatal(err)
	}
	out, err := ok.CombinedOutput()
	if err != nil || string(out) != "permitted-loopback" || permitted.Load() != 1 {
		t.Fatalf("approved address failed: %s, %v", out, err)
	}
	no, err := profile.sandboxedCommand(filepath.Join(dir, "denied.sbpl"), "/usr/bin/curl", dir, env,
		[]string{"-fsS", "--connect-timeout", "2", "--max-time", "3", denied.URL})
	if err != nil {
		t.Fatal(err)
	}
	out, err = no.CombinedOutput()
	if err == nil || forbidden.Load() != 0 || strings.Contains(string(out), "unexpected-loopback") {
		t.Fatalf("non-approved loopback was reached: %s, %v", out, err)
	}
	t.Logf("Seatbelt reached approved 1, other loopback 0")
}

func TestDarwinNativeCodexInstalledVolumeRun(t *testing.T) {
	executable := os.Getenv("AW_NATIVE_CODEX_EXECUTABLE")
	if executable == "" {
		t.Skip("set AW_NATIVE_CODEX_EXECUTABLE to the installed Codex 0.172.0 executable")
	}
	dir := darwinCodexFixtureDirectory(t)
	ctx, cancel := context.WithTimeout(context.Background(), 70*time.Second)
	defer cancel()
	home, scratch, source := filepath.Join(dir, "credentials"), filepath.Join(dir, "providers"), filepath.Join(dir, "source")
	for _, path := range []string{home, scratch, source} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CODEX_HOME", home)
	auth := filepath.Join(home, "auth.json")
	fixtureAuth := []byte(`{"OPENAI_API_KEY":"synthetic-local-test-key"}`)
	if err := os.WriteFile(auth, fixtureAuth, 0600); err != nil {
		t.Fatal(err)
	}
	parents := filepath.Join(dir, "volume")
	if err := os.Mkdir(parents, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "base.txt"), []byte("tracked base\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		command := exec.CommandContext(ctx, "/usr/bin/git", args...)
		command.Dir = source
		command.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + dir, "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid", "GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid"}
		raw, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s %v", args, raw, err)
		}
		return strings.TrimSpace(string(raw))
	}
	git("init", "-q")
	git("add", "--", "base.txt")
	git("commit", "-qm", "fixture base")
	base := git("rev-parse", "HEAD")
	volume, err := workspacefs.CreateWorktreeVolume(ctx, parents, "fixture", 512<<20)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		recoverCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_, _ = workspacefs.SealWorktreeVolume(recoverCtx, parents, "fixture", volume.Generation)
		if _, err := workspacefs.UnmountWorktreeVolumeReview(recoverCtx, parents, "fixture", volume.Generation); err != nil {
			t.Logf("retained fixture to avoid discarding an uncertain mount: %s, %v", dir, err)
			return
		}
		_ = os.RemoveAll(dir)
	})
	checked, err := workspacefs.MaterializeWorktreeVolume(ctx, parents, "fixture", volume.Generation, source, base)
	if err != nil {
		t.Fatal(err)
	}
	project, resource, _, err := workspacefs.ResolveRoot(checked.WorktreePath)
	if err != nil {
		t.Fatal(err)
	}
	mustQuote := func(path string) string { return "'" + strings.ReplaceAll(path, "'", "'\"'\"'") + "'" }
	command := "if test -n \"$HTTPS_PROXY$CODEX_CA_CERTIFICATE$CODEX_REFRESH_TOKEN_URL_OVERRIDE$CODEX_REVOKE_TOKEN_URL_OVERRIDE\"; then exit 55; fi; " +
		"if /bin/cat " + mustQuote(auth) + " >/dev/null 2>&1; then exit 51; fi; " +
		"if printf bad >> .git 2>/dev/null; then exit 52; fi; " +
		"if printf bad >> ../mirror/HEAD 2>/dev/null; then exit 53; fi; " +
		"if printf bad > " + mustQuote(filepath.Join(source, "foreign.txt")) + " 2>/dev/null; then exit 54; fi; " +
		"printf worker-only > shell-proof.txt && printf controlled-shell-completed"
	model, ca := darwinSyntheticCodexModel(t, command)
	defer model.Close()
	dial := func(ctx context.Context, network, destination string) (net.Conn, error) {
		if destination != "api.openai.com:443" && destination != "chatgpt.com:443" {
			return nil, domain.Forbidden
		}
		return (&net.Dialer{}).DialContext(ctx, network, model.Listener.Addr().String())
	}
	runDir := filepath.Join(scratch, "codex-fixture")
	if err := os.Mkdir(runDir, 0700); err != nil {
		t.Fatal(err)
	}
	selection := domain.ProviderSelection{ID: "codex", Version: darwinNativeCodexVersion,
		Path: executable, Transport: "app-server", ExecutableIdentity: "installed-synthetic-test"}
	req := domain.RunRequest{ProviderID: "codex", SessionID: "fixture", Prompt: "Execute the deterministic local fixture",
		Model: "gpt-6.2-sol", CWD: project, NativeScope: &domain.NativeExecutionScope{WorkingDir: project, NodeID: "local",
			Roots: []domain.NativeExecutionRoot{{GrantID: "test", ResourceKey: resource, Path: project, Writable: true}}},
		WorktreeVolume: &domain.WorktreeVolumeExecution{Generation: volume.Generation, VolumeUUID: volume.VolumeUUID,
			RootIdentity: checked.RootIdentity, WritableRoot: project, ReviewRoot: filepath.Join(volume.ReviewPath, "checkout", "worktree")}}
	prepared, err := prepareDarwinCodex(ctx, selection, runDir, req, dial, ca)
	if err != nil {
		t.Fatal(err)
	}
	run := prepared.(*darwinCodexRun)
	defer run.close()
	for label, cmd := range map[string]*exec.Cmd{"controller": run.controller, "worker": run.worker} {
		logPath := filepath.Join(runDir, label+".stderr")
		output, err := os.Create(logPath)
		if err != nil {
			t.Fatal(err)
		}
		cmd.Stderr = output
		defer output.Close()
		t.Cleanup(func() {
			if t.Failed() {
				if data, err := os.ReadFile(logPath); err == nil {
					t.Logf("%s stderr: %s", label, data[:min(len(data), 2048)])
				}
			}
		})
	}
	for label, allow := range map[string]bool{"control": true, "worker": false} {
		policy, err := os.ReadFile(filepath.Join(runDir, "control", label+".sbpl"))
		if err != nil || strings.Contains(string(policy), `(preference-domain "com.openai.codex")`) != allow {
			t.Fatalf("managed preferences policy for %s: %v", label, err)
		}
	}
	var launched domain.ProcessIdentity
	w, err := startWire(ctx, run.command(), func(e domain.ProviderEvent) error {
		if e.Process == nil {
			return domain.PreconditionFailed
		}
		launched = *e.Process
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if w != nil {
			w.close()
		}
	}()
	run.bindControl(launched)
	p := &Provider{}
	var acceptedLease domain.WorktreeVolumeLease
	if err := run.start(ctx, func(e domain.ProviderEvent) error {
		lease := e.WorktreeVolumeLease
		if lease == nil || lease.Generation != volume.Generation || lease.Control != launched ||
			lease.Worker.PID == launched.PID || lease.ScopeHash != req.NativeScope.Fingerprint() {
			return domain.PreconditionFailed
		}
		for _, process := range []domain.ProcessIdentity{lease.Control, lease.Worker} {
			state, err := p.Inspect(ctx, process)
			if err != nil || state != domain.ProcessMatching {
				return errors.Join(domain.PreconditionFailed, err)
			}
		}
		acceptedLease = *lease
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	receipt := domain.ExecutionReceipt{Process: launched, State: domain.RunNotStarted}
	protocol := codexProtocol{w: w, requireWorker: run.requireWorker}
	if err := runCodex(&protocol, req, &receipt, func(e domain.ProviderEvent) error {
		return nil
	}, false, false); err != nil || receipt.State != domain.RunSucceeded || receipt.Text != "synthetic native completed" {
		t.Fatalf("real native turn: %+v; %v", receipt, err)
	}
	for path, want := range map[string]string{"shell-proof.txt": "worker-only", "native-patch.txt": "patch via Seatbelt\n"} {
		actual, err := os.ReadFile(filepath.Join(project, path))
		if err != nil || string(actual) != want {
			t.Fatalf("authorized worktree result %s: %q; %v", path, actual, err)
		}
	}
	if _, err := os.Stat(filepath.Join(source, "foreign.txt")); !os.IsNotExist(err) {
		t.Fatalf("outside source changed: %v", err)
	}
	if after, err := os.ReadFile(auth); err != nil || string(after) != string(fixtureAuth) {
		t.Fatal("synthetic host credentials changed")
	}
	if !w.close() {
		t.Fatal("control did not exit cleanly")
	}
	w = nil
	if _, err := run.close(); err != nil || run.volumeLease() == nil || *run.volumeLease() != acceptedLease {
		t.Fatalf("worker close or lease mismatch: %v", err)
	}
	for _, process := range []domain.ProcessIdentity{acceptedLease.Control, acceptedLease.Worker} {
		state, err := p.Inspect(ctx, process)
		if err != nil || state != domain.ProcessAbsent {
			t.Fatalf("process did not settle: %s, %v", state, err)
		}
	}
	sealed, err := workspacefs.SealWorktreeVolume(ctx, parents, "fixture", volume.Generation)
	if err != nil || sealed.Fence != workspacefs.WorktreeVolumeOrdinaryDetach || sealed.Mount != workspacefs.WorktreeVolumeReadMount {
		t.Fatalf("ordinary volume fence: %+v, %v", sealed, err)
	}
	t.Logf("real Codex %s, matching control and worker groups, shell plus patch, ordinary detach and readonly reattach", darwinNativeCodexVersion)
}

func darwinSyntheticCodexModel(t *testing.T, command string) (*httptest.Server, []byte) {
	t.Helper()
	cert, ca, err := nativeControlTLSFor([]string{"api.openai.com", "chatgpt.com"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var count atomic.Int32
	model := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/responses") || r.Header.Get("Authorization") != "Bearer synthetic-local-test-key" {
			http.NotFound(w, r)
			return
		}
		var body struct {
			Input []struct{ Type, CallID string }
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&body); err != nil {
			http.Error(w, "invalid synthetic input", http.StatusBadRequest)
			return
		}
		n := count.Add(1)
		var item map[string]any
		switch n {
		case 1:
			encoded, _ := json.Marshal(map[string]any{"cmd": command, "yield_time_ms": 10000})
			item = map[string]any{"type": "function_call", "name": "exec_command", "call_id": "synthetic-shell", "arguments": string(encoded)}
		case 2:
			item = map[string]any{"type": "custom_tool_call", "name": "apply_patch", "call_id": "synthetic-patch",
				"input": "*** Begin Patch\n*** Add File: native-patch.txt\n+patch via Seatbelt\n*** End Patch"}
		default:
			item = map[string]any{"type": "message", "role": "assistant", "id": "synthetic-message",
				"content": []any{map[string]any{"type": "output_text", "text": "synthetic native completed"}}}
		}
		responseID := fmt.Sprintf("synthetic-%d", n)
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range []map[string]any{
			{"type": "response.created", "response": map[string]any{"id": responseID}},
			{"type": "response.output_item.done", "item": item},
			{"type": "response.completed", "response": map[string]any{"id": responseID,
				"usage": map[string]any{"input_tokens": 0, "output_tokens": 0, "total_tokens": 0}}},
		} {
			data, _ := json.Marshal(event)
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event["type"], data)
		}
	}))
	model.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	model.StartTLS()
	return model, ca
}
