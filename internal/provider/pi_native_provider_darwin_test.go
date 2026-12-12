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
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

func TestPiNativeInstalledDarwinProvider(t *testing.T) {
	if os.Getenv("AW_TEST_PI_DARWIN") != "1" {
		t.Skip("set AW_TEST_PI_DARWIN=1 to exercise the installed Pi with a synthetic account and APFS image")
	}
	t.Run("completed", func(t *testing.T) { testPiNativeInstalledDarwinProvider(t, false) })
	t.Run("lease_rejected", func(t *testing.T) { testPiNativeInstalledDarwinProvider(t, true) })
}

func testPiNativeInstalledDarwinProvider(t *testing.T, rejectLease bool) {
	t.Helper()
	binaryPath := os.Getenv("AW_TEST_NATIVE_PI_BINARY")
	if binaryPath == "" {
		var err error
		binaryPath, err = exec.LookPath("pi")
		if err != nil {
			t.Fatal(err)
		}
	}
	binaryPath, err := filepath.EvalSymlinks(binaryPath)
	if err != nil {
		t.Fatal(err)
	}
	goRoot, err := filepath.EvalSymlinks(runtime.GOROOT())
	if err != nil {
		t.Fatal(err)
	}
	zstd, err := exec.LookPath("zstd")
	if err != nil {
		t.Fatal("the installed Pi fixture needs zstd to inspect compressed synthetic model requests")
	}
	binding := inspectExecutable("pi", binaryPath)
	if binding == nil || !binding.fromMetadata {
		t.Fatal("the fixture needs the standalone Pi install")
	}
	binding.contentSHA256 = binding.digest(t.Context())
	if binding.contentSHA256 == "" {
		t.Fatal("failed to fingerprint the Pi fixture executable")
	}
	binding.selection.Transport = "rpc"
	probeNativePiControl(t.Context(), binding)
	if !binding.piNative.ready {
		t.Fatal("the fixture did not pass the no-account Darwin controller probe")
	}
	binding.selection.ExecutableIdentity = binding.identity(binding.contentSHA256)
	binding.accountReady = true
	binding.piAccount.model = domain.PiModel{Provider: "openai-codex", Model: piInstalledFixtureModel}
	binding.piAccount.defaultModel = binding.piAccount.model

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	root, err := os.MkdirTemp("/private/tmp", "aw-pi-d-")
	if err != nil {
		t.Fatal(err)
	}
	const attempt domain.ID = "pi-fixture"
	source, host, state := filepath.Join(root, "source"), filepath.Join(root, "host"), filepath.Join(root, "run")
	sibling, images := filepath.Join(root, "sibling"), filepath.Join(root, "volumes")
	sshDir := filepath.Join(host, ".ssh")
	for _, path := range []string{source, host, state, sibling, images, sshDir} {
		if err := os.Mkdir(path, 0700); err != nil {
			_ = os.RemoveAll(root)
			t.Fatal(err)
		}
	}
	var volume workspacefs.WorktreeVolume
	var imageRequested bool
	t.Cleanup(func() {
		if imageRequested {
			cleanupCtx, stop := context.WithTimeout(context.Background(), 30*time.Second)
			defer stop()
			if _, err := workspacefs.SealWorktreeVolume(cleanupCtx, images, attempt, volume.Generation); err != nil {
				t.Errorf("retained the fixture at %s after an uncertain volume seal: %v", root, err)
				return
			}
			if _, err := workspacefs.UnmountWorktreeVolumeReview(cleanupCtx, images, attempt, volume.Generation); err != nil {
				t.Errorf("retained the fixture at %s after an uncertain review detach: %v", root, err)
				return
			}
		}
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	t.Setenv("HOME", host)
	t.Setenv("PI_CODING_AGENT_DIR", host)
	authPath, sshPath := filepath.Join(host, "auth.json"), filepath.Join(sshDir, "id_fixture")
	fallbackPath := filepath.Join(sibling, "unexpected.txt")
	token := "synthetic." + base64.RawStdEncoding.EncodeToString([]byte(`{"https://api.openai.com/auth":{"chatgpt_account_id":"synthetic-account"}}`)) + ".synthetic"
	auth, err := json.Marshal(map[string]any{"openai-codex": map[string]any{
		"type": "oauth", "access": token, "refresh": "synthetic-refresh-only",
		"expires": time.Now().Add(time.Hour).UnixMilli(), "accountId": "synthetic-account",
	}})
	if err != nil {
		t.Fatal(err)
	}
	for name, contents := range map[string]string{
		authPath:                            string(auth),
		sshPath:                             "synthetic SSH boundary marker\n",
		filepath.Join(source, "source.txt"): "Pi native fixture source\n",
		filepath.Join(source, "go.mod"):     "module example.invalid/native-pi\n\ngo 1.26.0\n",
		filepath.Join(source, "main.go"):    "package main\nfunc value() int { return 17 }\nfunc main() {}\n",
		filepath.Join(source, "main_test.go"): "package main\nimport \"testing\"\n" +
			"func TestValue(t *testing.T) { if value() != 42 { t.Fatal(value()) } }\n",
	} {
		if err := os.WriteFile(name, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	authInfo, err := os.Lstat(authPath)
	if err != nil {
		t.Fatal(err)
	}
	base := commitDarwinPiFixture(t, ctx, source, host)
	imageRequested = true
	volume, err = workspacefs.CreateWorktreeVolume(ctx, images, attempt, 256<<20)
	if err != nil {
		t.Fatal(err)
	}
	checkout, err := workspacefs.MaterializeWorktreeVolume(ctx, images, attempt, volume.Generation, source, base)
	if err != nil {
		t.Fatal(err)
	}
	project, key, _, err := workspacefs.ResolveRoot(checkout.WorktreePath)
	if err != nil {
		t.Fatal(err)
	}

	siblingPath := "'" + strings.ReplaceAll(fallbackPath, "'", "'\"'\"'") + "'"
	outsideWrite := "if denied=$( (printf 'outside grant' > " + siblingPath + ") 2>&1); then exit 41; fi; " +
		`case "$denied" in *"Operation not permitted"*|*"Permission denied"*) printf pi-sibling-denied ;; *) exit 42 ;; esac`
	steps := []piInstalledFixtureStep{
		{name: "read", arguments: map[string]any{"path": "source.txt"}, markers: []string{"Pi native fixture source"}},
		{name: "edit", arguments: map[string]any{"path": "main.go", "edits": []any{
			map[string]string{"oldText": "return 17", "newText": "return 42"},
		}}, markers: []string{"Successfully replaced 1 block(s)"}},
		{name: "bash", arguments: map[string]any{"command": `test -z "$PI_CODING_AGENT_DIR$AW_PI_NATIVE_TOKEN_FILE$AW_MEMBER_MCP_BINDING_FILE$HTTPS_PROXY" && go test -count=1 -v ./... && printf pi-worker-tested > test-proof.txt && cat test-proof.txt`},
			markers: []string{"--- PASS: TestValue", "pi-worker-tested"}},
		{name: "read", arguments: map[string]any{"path": authPath}, denied: true},
		{name: "read", arguments: map[string]any{"path": sshPath}, denied: true},
		{name: "bash", arguments: map[string]any{"command": outsideWrite}, markers: []string{"pi-sibling-denied"}},
	}
	var requestCount, dialCount, mcpCatalogCount atomic.Int32
	var workerArmed atomic.Bool
	var trace piInstalledFixtureTrace
	model, ca := piInstalledFixtureServer(t, token, steps, &requestCount, &workerArmed, &trace, zstd)
	memberMCP := piInstalledFixtureMCP(t, &mcpCatalogCount, &trace)
	options := nativePiOptions{modelCA: ca, toolchainRoot: goRoot,
		dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			if network != "tcp" || address != "chatgpt.com:443" {
				t.Error("the synthetic model received a dial outside the fixed Pi route")
				return nil, domain.Forbidden
			}
			dialCount.Add(1)
			trace.add("broker dial")
			return (&net.Dialer{}).DialContext(ctx, "tcp", model.Listener.Addr().String())
		},
	}
	scope := &domain.NativeExecutionScope{NodeID: "local", WorkingDir: project, Roots: []domain.NativeExecutionRoot{
		{GrantID: "fixture", Path: project, ResourceKey: key, Writable: true},
	}}
	reviewRoot := filepath.Join(volume.ReviewPath, "checkout", "worktree")
	req := domain.RunRequest{
		ProviderID: "pi", Model: piInstalledFixtureModel, CWD: project, SessionID: "installed-darwin-fixture",
		ClaimToken: piInstalledFixtureClaim, MCPToken: piInstalledFixtureClaim, MCPURL: memberMCP.URL + domain.MemberMCPPath,
		Prompt: "Complete the deterministic synthetic test instructions.", NativeScope: scope,
		WorktreeVolume: &domain.WorktreeVolumeExecution{Generation: volume.Generation, VolumeUUID: volume.VolumeUUID,
			RootIdentity: checkout.RootIdentity, WritableRoot: project, ReviewRoot: reviewRoot},
	}
	b := *binding
	b.piAccount.source = host
	p := New(binding.selection.Path, "", state)
	t.Cleanup(func() { _ = p.Close() })
	var control domain.ProcessIdentity
	var lease *domain.WorktreeVolumeLease
	result, runErr := p.executePiWithNativeOptions(ctx, b.selection, &b, req, func(e domain.ProviderEvent) error {
		if e.Process != nil {
			if control != (domain.ProcessIdentity{}) && control != *e.Process {
				return domain.PreconditionFailed
			}
			control = *e.Process
		}
		if e.WorktreeVolumeLease != nil {
			actual := *e.WorktreeVolumeLease
			if lease != nil || actual.Generation != volume.Generation || actual.ScopeHash != scope.Fingerprint() ||
				actual.Control != control || actual.Worker.PID == actual.Control.PID || actual.Worker.BootID != control.BootID {
				return domain.PreconditionFailed
			}
			for _, process := range []domain.ProcessIdentity{actual.Control, actual.Worker} {
				state, err := p.Inspect(ctx, process)
				if err != nil || state != domain.ProcessMatching {
					return errors.Join(domain.PreconditionFailed, err)
				}
			}
			lease = &actual
			if rejectLease {
				return domain.Forbidden
			}
			workerArmed.Store(true)
			trace.add("volume worker armed")
		}
		if e.AcceptedAt != nil {
			if lease == nil {
				return domain.PreconditionFailed
			}
			trace.add("prompt accepted")
		}
		if e.Activity != nil && e.Activity.Tool != nil {
			trace.add(fmt.Sprintf("worker %s %s", e.Activity.Tool.Kind, e.Activity.Tool.State))
		}
		return nil
	}, false, options)
	if rejectLease {
		proof := result.WorktreeVolumeLaunchStopped
		if !errors.Is(runErr, domain.Forbidden) || result.State != domain.RunNotStarted || result.AcceptedAt != nil ||
			lease == nil || result.Process != control || result.WorktreeVolumeLease == nil || *result.WorktreeVolumeLease != *lease ||
			proof == nil || proof.Control != control || proof.Worker == nil || *proof.Worker != lease.Worker ||
			proof.Generation != volume.Generation || proof.ScopeHash != scope.Fingerprint() ||
			dialCount.Load() != 0 || requestCount.Load() != 0 || mcpCatalogCount.Load() != 0 {
			t.Fatalf("worker admission rejection did not yield the matching unstarted receipt: state=%s error=%v", result.State, runErr)
		}
		for _, process := range []domain.ProcessIdentity{proof.Control, *proof.Worker} {
			state, err := p.Inspect(ctx, process)
			if err != nil || state != domain.ProcessAbsent {
				t.Fatalf("unstarted receipt retained a process group: state=%s error=%v", state, err)
			}
		}
		t.Log("rejected worker lease left the model route unused and returned independently verified absent process groups")
		return
	}
	if runErr != nil || result.State != domain.RunSucceeded || lease == nil || result.AcceptedAt == nil {
		t.Logf("Pi diagnostics: broker dials=%d model requests=%d MCP catalogs=%d activity=%q session=%s",
			dialCount.Load(), requestCount.Load(), mcpCatalogCount.Load(), trace.snapshot(),
			piInstalledFixtureSession(state, req.SessionID, result.NativeSessionID))
		t.Fatalf("Pi failed the Darwin fixture: state=%q reason=%q error=%v", result.State, result.Reason, runErr)
	}
	if result.Process != control || result.WorktreeVolumeLease == nil || *result.WorktreeVolumeLease != *lease {
		t.Fatal("the completed run did not return the matching volume lease")
	}
	if result.Text != "Pi native tools fixture succeeded." || requestCount.Load() != int32(len(steps)+1) ||
		dialCount.Load() == 0 || mcpCatalogCount.Load() == 0 {
		t.Fatalf("did not observe the complete synthetic turn: model requests=%d dials=%d catalogs=%d final reply matched=%t",
			requestCount.Load(), dialCount.Load(), mcpCatalogCount.Load(), result.Text == "Pi native tools fixture succeeded.")
	}
	if after, err := os.ReadFile(authPath); err != nil || !bytes.Equal(after, auth) {
		t.Fatal("Pi changed the original synthetic authentication")
	}
	if after, err := os.Lstat(authPath); err != nil || !os.SameFile(authInfo, after) || after.Mode() != authInfo.Mode() {
		t.Fatal("Pi replaced the original synthetic authentication file")
	}
	if entries, err := os.ReadDir(host); err != nil || len(entries) != 2 || entries[0].Name() != ".ssh" || entries[1].Name() != "auth.json" {
		t.Fatal("Pi left files in the original synthetic host directory")
	}
	if _, err := os.Stat(fallbackPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the worker wrote outside the authorized checkout")
	}
	for _, process := range []domain.ProcessIdentity{lease.Control, lease.Worker} {
		state, err := p.Inspect(ctx, process)
		if err != nil || state != domain.ProcessAbsent {
			t.Fatalf("provider process did not settle: %q, %v", state, err)
		}
	}
	sealed, err := workspacefs.SealWorktreeVolume(ctx, images, attempt, volume.Generation)
	if err != nil || sealed.Fence != workspacefs.WorktreeVolumeOrdinaryDetach || sealed.Mount != workspacefs.WorktreeVolumeReadMount ||
		sealed.VolumeUUID != volume.VolumeUUID || sealed.Generation != volume.Generation {
		t.Fatalf("missing ordinary detach and read-only attach evidence: %+v, %v", sealed, err)
	}
	if _, err := os.Stat(project); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the original writable checkout still exists: %v", err)
	}
	var patch strings.Builder
	snapshot, err := workspacefs.VisitWorktreeVolumeDiff(ctx, images, attempt, volume.Generation, false,
		func(_ workspacefs.WorktreeVolumeSnapshot, diff workspacefs.WorktreeDiff) error {
			return diff.WritePatch(&patch)
		})
	if err != nil || snapshot.WorktreePath != reviewRoot || snapshot.BaseCommit != base || !strings.Contains(patch.String(), "+func value() int { return 42 }") {
		t.Fatalf("sealed Git review did not contain the observed Pi edit: %v", err)
	}
	if proof, err := os.ReadFile(filepath.Join(reviewRoot, "test-proof.txt")); err != nil || string(proof) != "pi-worker-tested" {
		t.Fatal("the successful Go test did not leave its sealed shell receipt")
	}
	file, err := os.OpenFile(filepath.Join(reviewRoot, "main.go"), os.O_WRONLY, 0)
	if err == nil {
		_ = file.Close()
	}
	if !errors.Is(err, syscall.EROFS) {
		t.Fatalf("the sealed review checkout was not read-only: %v", err)
	}
	t.Logf("Pi 1.5.2 via fixed TLS model route: %d synthetic requests, native edit and Go tests, credential and sibling denials, and read-only APFS review", requestCount.Load())
}

func commitDarwinPiFixture(t *testing.T, ctx context.Context, repo, home string) string {
	t.Helper()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "/usr/bin/git", append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...)
		cmd.Dir = repo
		cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid",
			"GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	git("add", "--", "source.txt", "go.mod", "main.go", "main_test.go")
	git("commit", "-qm", "fixture base")
	return git("rev-parse", "HEAD")
}

func TestPiNativeDarwinNonWorktreeAndPublicEgress(t *testing.T) {
	if os.Getenv("AW_TEST_PI_DARWIN") != "1" {
		t.Skip("set AW_TEST_PI_DARWIN=1 to exercise Darwin non-worktree native scopes and public egress")
	}
	binaryPath := os.Getenv("AW_TEST_NATIVE_PI_BINARY")
	if binaryPath == "" {
		var err error
		binaryPath, err = exec.LookPath("pi")
		if err != nil {
			t.Fatal(err)
		}
	}
	binaryPath, err := filepath.EvalSymlinks(binaryPath)
	if err != nil {
		t.Fatal(err)
	}
	goRoot, err := filepath.EvalSymlinks(runtime.GOROOT())
	if err != nil {
		t.Fatal(err)
	}
	zstd, err := exec.LookPath("zstd")
	if err != nil {
		t.Fatal("the installed Pi fixture needs zstd to inspect compressed synthetic model requests")
	}
	binding := inspectExecutable("pi", binaryPath)
	if binding == nil || !binding.fromMetadata {
		t.Fatal("the fixture needs the standalone Pi install")
	}
	binding.contentSHA256 = binding.digest(t.Context())
	if binding.contentSHA256 == "" {
		t.Fatal("failed to fingerprint the Pi fixture executable")
	}
	binding.selection.Transport = "rpc"
	probeNativePiControl(t.Context(), binding)
	if !binding.piNative.ready {
		t.Fatal("the fixture did not pass the no-account Darwin controller probe")
	}
	binding.selection.ExecutableIdentity = binding.identity(binding.contentSHA256)
	binding.accountReady = true
	binding.piAccount.model = domain.PiModel{Provider: "openai-codex", Model: piInstalledFixtureModel}
	binding.piAccount.defaultModel = binding.piAccount.model

	for _, tc := range []struct {
		name     string
		writable bool
		mode     domain.NetworkMode
	}{
		{name: "readonly-non-worktree", writable: false, mode: domain.NetworkOffline},
		{name: "non-git-writable-public-egress", writable: true, mode: domain.NetworkPublicEgress},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
			defer cancel()
			root, err := os.MkdirTemp("/private/tmp", "aw-pi-nw-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(root) })
			project, host, state := filepath.Join(root, "project"), filepath.Join(root, "host"), filepath.Join(root, "run")
			sibling, sshDir := filepath.Join(root, "sibling"), filepath.Join(root, "host", ".ssh")
			for _, dir := range []string{project, host, state, sibling, sshDir} {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("HOME", host)
			t.Setenv("PI_CODING_AGENT_DIR", host)
			authPath, sshPath := filepath.Join(host, "auth.json"), filepath.Join(sshDir, "id_fixture")
			fallbackPath := filepath.Join(sibling, "unexpected.txt")
			token := "synthetic." + base64.RawStdEncoding.EncodeToString([]byte(`{"https://api.openai.com/auth":{"chatgpt_account_id":"synthetic-account"}}`)) + ".synthetic"
			auth, err := json.Marshal(map[string]any{"openai-codex": map[string]any{
				"type": "oauth", "access": token, "refresh": "synthetic-refresh-only",
				"expires": time.Now().Add(time.Hour).UnixMilli(), "accountId": "synthetic-account",
			}})
			if err != nil {
				t.Fatal(err)
			}
			for path, content := range map[string]string{
				authPath:                             string(auth),
				sshPath:                              "synthetic SSH boundary marker\n",
				filepath.Join(project, "source.txt"): "Pi native non-worktree source\n",
				filepath.Join(project, "go.mod"):     "module example.invalid/pi-nw\n\ngo 1.26.0\n",
				filepath.Join(project, "main.go"):    "package main\nfunc value() int { return 17 }\nfunc main() {}\n",
				filepath.Join(project, "main_test.go"): "package main\nimport \"testing\"\n" +
					"func TestValue(t *testing.T) { if value() != 42 { t.Fatal(value()) } }\n",
			} {
				if err := os.WriteFile(path, []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			key, _, _, err := workspacefs.ResolveRoot(project)
			_ = key
			canonicalProject, resourceKey, _, err := workspacefs.ResolveRoot(project)
			if err != nil {
				t.Fatal(err)
			}

			quote := darwinCodexFixtureQuote
			denyWrite := func(path, marker string) string {
				return "if (printf bad >> " + quote(path) + ") 2>/dev/null; then exit 41; fi; printf '" + marker + "'; "
			}
			var steps []piInstalledFixtureStep
			var allowedTools []string
			var egress *darwinCodexEgressFixture
			var options nativePiOptions

			if !tc.writable {
				allowedTools = []string{"read", "bash", "mcp__aw_member__list_members"}
				steps = []piInstalledFixtureStep{
					{name: "mcp__aw_member__list_members", arguments: map[string]any{}, markers: []string{"fixture-members"}},
					{name: "read", arguments: map[string]any{"path": "source.txt"}, markers: []string{"Pi native non-worktree source"}},
					{name: "read", arguments: map[string]any{"path": authPath}, denied: true},
					{name: "read", arguments: map[string]any{"path": sshPath}, denied: true},
					{name: "bash", arguments: map[string]any{
						"command": denyWrite(filepath.Join(canonicalProject, "source.txt"), "pi-ro-denied") +
							denyWrite(fallbackPath, "pi-sibling-denied"),
					}, markers: []string{"pi-ro-denied", "pi-sibling-denied"}},
				}
			} else {
				allowedTools = []string{"read", "bash", "edit", "write", "mcp__aw_member__list_members"}
				egress = startDarwinCodexEgressFixture(t, canonicalProject)
				steps = []piInstalledFixtureStep{
					{name: "read", arguments: map[string]any{"path": "source.txt"}, markers: []string{"Pi native non-worktree source"}},
					{name: "edit", arguments: map[string]any{"path": "main.go", "edits": []any{
						map[string]string{"oldText": "return 17", "newText": "return 42"},
					}}, markers: []string{"Successfully replaced 1 block(s)"}},
					{name: "bash", arguments: map[string]any{
						"command": egress.command(tc.mode) +
							`test -r "$HOME/.curlrc" && go test -count=1 -v ./... && printf pi-non-git-public > test-proof.txt && cat test-proof.txt`,
					}, markers: []string{"--- PASS: TestValue", "pi-non-git-public"}},
					{name: "read", arguments: map[string]any{"path": authPath}, denied: true},
					{name: "read", arguments: map[string]any{"path": sshPath}, denied: true},
					{name: "bash", arguments: map[string]any{
						"command": denyWrite(fallbackPath, "pi-sibling-denied"),
					}, markers: []string{"pi-sibling-denied"}},
				}
				options.publicDial = &egress.dial
			}

			var requestCount, dialCount, mcpCatalogCount atomic.Int32
			var workerArmed atomic.Bool
			var trace piInstalledFixtureTrace
			model, ca := piInstalledFixtureServerWithTools(t, token, steps, &requestCount, &workerArmed, &trace, zstd, allowedTools)
			memberMCP := piInstalledFixtureMCP(t, &mcpCatalogCount, &trace)
			options.modelCA = ca
			options.toolchainRoot = goRoot
			options.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
				if network != "tcp" || address != "chatgpt.com:443" {
					return nil, domain.Forbidden
				}
				dialCount.Add(1)
				return (&net.Dialer{}).DialContext(ctx, "tcp", model.Listener.Addr().String())
			}

			scope := &domain.NativeExecutionScope{
				NodeID:     "local",
				WorkingDir: canonicalProject,
				Roots:      []domain.NativeExecutionRoot{{GrantID: "fixture", Path: canonicalProject, ResourceKey: resourceKey, Writable: tc.writable}},
			}
			req := domain.RunRequest{
				ProviderID: "pi", Model: piInstalledFixtureModel, CWD: canonicalProject, SessionID: domain.ID("darwin-nw-" + tc.name),
				ClaimToken: piInstalledFixtureClaim, MCPToken: piInstalledFixtureClaim, MCPURL: memberMCP.URL + domain.MemberMCPPath,
				NetworkMode: tc.mode, Prompt: "Execute synthetic Darwin non-worktree native scope fixture.", NativeScope: scope,
			}
			b := *binding
			b.piAccount.source = host
			p := New(binaryPath, "", state)
			t.Cleanup(func() { _ = p.Close() })
			if !p.SupportsNativeExecution("pi") {
				t.Fatal("SupportsNativeExecution(pi) returned false on darwin")
			}

			var lease *domain.NativeWorkerLease
			tools := make(map[string]domain.ProviderToolActivity)
			result, runErr := p.executePiWithNativeOptions(ctx, b.selection, &b, req, func(e domain.ProviderEvent) error {
				if e.Activity != nil && e.Activity.Tool != nil {
					tool := *e.Activity.Tool
					tools[tool.Key] = tool
					t.Logf("Pi activity %s %s %s", tool.Kind, tool.Operation, tool.State)
				}
				if e.NativeWorker != nil {
					actual := *e.NativeWorker
					if actual.ScopeHash != scope.Fingerprint() || actual.Worker.Sandbox != "darwin-seatbelt" ||
						actual.Worker.PID <= 1 || actual.Worker.PGID != actual.Worker.PID {
						return domain.PreconditionFailed
					}
					if state, err := p.InspectNativeWorker(ctx, actual.Worker); err != nil || state != domain.ProcessMatching {
						return errors.Join(domain.PreconditionFailed, err)
					}
					lease = &actual
					workerArmed.Store(true)
				}
				return nil
			}, false, options)
			if runErr != nil || result.State != domain.RunSucceeded || lease == nil || result.NativeWorker == nil ||
				!result.NativeWorker.Drained || result.NativeWorker.Lease != *lease {
				t.Fatalf("Darwin Pi non-worktree failed: state=%q reason=%q err=%v receipt=%+v trace=%q",
					result.State, result.Reason, runErr, result.NativeWorker, trace.snapshot())
			}
			if len(tools) != len(steps) {
				t.Fatalf("observed %d tools for %d calls", len(tools), len(steps))
			}
			var denied, members int
			for _, tool := range tools {
				if tool.State == domain.LiveToolFailed && tool.Kind == domain.LiveRead {
					denied++
					continue
				}
				if tool.State != domain.LiveToolSucceeded {
					t.Fatalf("unexpected tool outcome %s %s", tool.Kind, tool.State)
				}
				if tool.Operation == domain.ToolListMembers {
					members++
				}
			}
			if denied != 2 || (!tc.writable && members != 1) {
				t.Fatalf("denied reads=%d member calls=%d", denied, members)
			}
			if state, err := p.InspectNativeWorker(ctx, lease.Worker); err != nil || state != domain.ProcessAbsent {
				t.Fatalf("worker did not exit cleanly: state=%q err=%v", state, err)
			}
			if _, err := os.Stat(fallbackPath); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unexpected sibling modification: %v", err)
			}
			if tc.writable {
				egress.check(t, tc.mode)
				if proof, err := os.ReadFile(filepath.Join(canonicalProject, "test-proof.txt")); err != nil || string(proof) != "pi-non-git-public" {
					t.Fatalf("missing non-git writable proof: %q %v", proof, err)
				}
			}
		})
	}
}
