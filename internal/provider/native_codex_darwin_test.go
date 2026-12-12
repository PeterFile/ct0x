package provider

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/proc"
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

func prepareInstalledDarwinCodexFixture(t *testing.T, executable, root string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), darwinCodexColdProbeLimit)
	defer cancel()
	if _, err := checkDarwinCodexCapability(ctx, executable, root); err != nil {
		t.Fatal(err)
	}
}

func darwinCodexFixtureTimeout(t *testing.T, limit time.Duration) time.Duration {
	t.Helper()
	raw := os.Getenv("AW_DARWIN_CODEX_FIXTURE_TIMEOUT")
	if raw == "" {
		return limit
	}
	timeout, err := time.ParseDuration(raw)
	if err != nil || timeout <= 0 {
		t.Fatalf("invalid AW_DARWIN_CODEX_FIXTURE_TIMEOUT: %q", raw)
	}
	return timeout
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
	for _, mode := range []domain.NetworkMode{domain.NetworkOffline, domain.NetworkPublicEgress} {
		t.Run(string(mode), func(t *testing.T) {
			testDarwinNativeCodexInstalledVolumeRun(t, mode)
		})
	}
}

func testDarwinNativeCodexInstalledVolumeRun(t *testing.T, mode domain.NetworkMode) {
	executable := os.Getenv("AW_NATIVE_CODEX_EXECUTABLE")
	if executable == "" {
		t.Skip("set AW_NATIVE_CODEX_EXECUTABLE to the installed Codex executable")
	}
	dir := darwinCodexFixtureDirectory(t)
	prepareInstalledDarwinCodexFixture(t, executable, dir)
	ctx, cancel := context.WithTimeout(context.Background(), darwinCodexFixtureTimeout(t, 70*time.Second))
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
	volumeRoot := os.Getenv("AW_DARWIN_CODEX_FIXTURE_VOLUME_ROOT")
	if volumeRoot != "" {
		if !filepath.IsAbs(volumeRoot) {
			t.Fatalf("fixture volume root must be absolute: %q", volumeRoot)
		}
		var err error
		parents, err = os.MkdirTemp(volumeRoot, "codex-volume-")
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("fixture APFS parent: %s", parents)
	} else if err := os.Mkdir(parents, 0700); err != nil {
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
			t.Logf("retained fixture to avoid discarding an uncertain mount: %s, volume parent %s, %v", dir, parents, err)
			return
		}
		if volumeRoot != "" {
			_ = os.RemoveAll(parents)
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
	egress := startDarwinCodexEgressFixture(t, project)
	command := "if test -n \"$CODEX_CA_CERTIFICATE$CODEX_REFRESH_TOKEN_URL_OVERRIDE$CODEX_REVOKE_TOKEN_URL_OVERRIDE\"; then exit 55; fi; " +
		"if /bin/cat " + darwinCodexFixtureQuote(auth) + " >/dev/null 2>&1; then exit 51; fi; " +
		"if (printf bad > " + darwinCodexFixtureQuote(auth) + ") 2>/dev/null; then exit 57; fi; " +
		"if printf bad >> .git 2>/dev/null; then exit 52; fi; " +
		"if printf bad >> ../mirror/HEAD 2>/dev/null; then exit 53; fi; " +
		"if printf bad > " + darwinCodexFixtureQuote(filepath.Join(source, "foreign.txt")) + " 2>/dev/null; then exit 54; fi; " +
		egress.command(mode) +
		"printf worker-only > shell-proof.txt && printf controlled-shell-completed"
	model, ca := darwinSyntheticCodexModel(t, command, nil)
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
	version, _ := proc.ExecutableMetadata("codex", executable)
	selection := domain.ProviderSelection{ID: "codex", Version: version,
		Path: executable, Transport: "app-server", ExecutableIdentity: "installed-synthetic-test"}
	mcp, mcpURL := startDarwinNativeMCPFixture(t, dir, domain.MemberMCPPath)
	req := domain.RunRequest{ProviderID: "codex", SessionID: "fixture", Prompt: "Execute the deterministic local fixture",
		MCPURL: mcpURL, MCPToken: mcp.token, Model: "gpt-6-luna", CWD: project, NetworkMode: mode, NativeScope: &domain.NativeExecutionScope{WorkingDir: project, NodeID: "local",
			Roots: []domain.NativeExecutionRoot{{GrantID: "test", ResourceKey: resource, Path: project, Writable: true}}},
		WorktreeVolume: &domain.WorktreeVolumeExecution{Generation: volume.Generation, VolumeUUID: volume.VolumeUUID,
			RootIdentity: checked.RootIdentity, WritableRoot: project, ReviewRoot: filepath.Join(volume.ReviewPath, "checkout", "worktree")}}
	prepared, err := prepareDarwinCodex(ctx, selection, runDir, req, dial, ca, &egress.dial)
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
	identity, err := identify(run.helper.cmd.Process.Pid)
	if err != nil || identity.PID == acceptedLease.Worker.PID || identity.PGID != acceptedLease.Worker.PGID {
		t.Fatalf("Code Mode host outside tracked worker process group: %+v; %v", identity, err)
	}
	receipt := domain.ExecutionReceipt{Process: launched, State: domain.RunNotStarted}
	protocol := codexProtocol{w: w, requireWorker: run.requireWorker}
	if err := runCodex(&protocol, req, &receipt, func(e domain.ProviderEvent) error {
		return nil
	}, false, false); err != nil || receipt.State != domain.RunSucceeded || receipt.Text != "synthetic native completed" {
		t.Fatalf("real native turn: %+v; %v", receipt, err)
	}
	mcp.checkHandshake(t)
	egress.check(t, mode)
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
	if live, err := identify(identity.PID); err == nil && live == identity {
		t.Fatal("Code Mode host survived completion")
	}
	for _, process := range []domain.ProcessIdentity{acceptedLease.Control, acceptedLease.Worker} {
		state, err := p.Inspect(ctx, process)
		if err != nil || state != domain.ProcessAbsent {
			t.Fatalf("process did not settle: %s, %v", state, err)
		}
	}
	if proof := run.volumeLaunchStopped(ctx); proof != nil {
		t.Fatalf("permitted run returned a stopped-launch proof: %+v", proof)
	}
	t.Run("prepare-cancelled", func(t *testing.T) {
		runDir, err := os.MkdirTemp(scratch, "codex-cancelled-")
		if err != nil {
			t.Fatal(err)
		}
		cancelled, stop := context.WithCancel(ctx)
		stop()
		if _, err := prepareDarwinCodex(cancelled, selection, runDir, req, dial, ca, &egress.dial); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled preparation returned %v", err)
		}
		if _, err := os.Stat(filepath.Join(runDir, "control", "application")); !os.IsNotExist(err) {
			t.Fatalf("cancelled preparation retained a staged executable: %v", err)
		}
	})
	if mode == domain.NetworkOffline {
		for _, stage := range []string{"worker-start-fails", "lease-rejected"} {
			t.Run(stage, func(t *testing.T) {
				assertDarwinStoppedLaunchFixture(t, ctx, scratch, selection, req, stage == "worker-start-fails")
			})
		}
	}
	sealed, err := workspacefs.SealWorktreeVolume(ctx, parents, "fixture", volume.Generation)
	if err != nil || sealed.Fence != workspacefs.WorktreeVolumeOrdinaryDetach || sealed.Mount != workspacefs.WorktreeVolumeReadMount {
		t.Fatalf("ordinary volume fence: %+v, %v", sealed, err)
	}
	t.Logf("real Codex %s, matching control and worker groups, shell plus patch, ordinary detach and readonly reattach", version)
}

const (
	darwinFixtureRegistry      = "packages.example.invalid"
	darwinFixtureMixedRegistry = "mixed.example.invalid"
)

type darwinCodexEgressFixture struct {
	dial                           darwinPublicEgressDial
	caPath, unrelatedURL           string
	resolves, mixedResolves, dials atomic.Int32
	endpoint, unrelated            atomic.Int32
}

func startDarwinCodexEgressFixture(t *testing.T, worktree string) *darwinCodexEgressFixture {
	t.Helper()
	fixture := &darwinCodexEgressFixture{caPath: filepath.Join(worktree, "fixture-upstream-ca.pem")}
	cert, ca, err := nativeControlTLSFor([]string{darwinFixtureRegistry, darwinFixtureMixedRegistry}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fixture.caPath, ca, 0600); err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture.endpoint.Add(1)
		if r.Method != http.MethodGet || r.Host != darwinFixtureRegistry || r.URL.Path != "/repo" ||
			r.Header.Get("Authorization") != "" || r.Header.Get("Proxy-Authorization") != "" {
			t.Error("worker forwarded an unexpected synthetic upstream request")
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, "synthetic-upstream")
	}))
	upstream.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	upstream.StartTLS()
	t.Cleanup(upstream.Close)
	unrelated := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fixture.unrelated.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(unrelated.Close)
	fixture.unrelatedURL = unrelated.URL
	public := netip.MustParseAddr("151.101.0.223")
	fixture.dial = darwinPublicEgressDial{
		resolve: func(_ context.Context, host string) ([]netip.Addr, error) {
			switch host {
			case darwinFixtureRegistry + ".":
				fixture.resolves.Add(1)
				return []netip.Addr{public}, nil
			case darwinFixtureMixedRegistry + ".":
				fixture.mixedResolves.Add(1)
				return []netip.Addr{public, netip.MustParseAddr("127.0.0.1")}, nil
			default:
				t.Errorf("unexpected worker DNS lookup for %q", host)
				return nil, domain.Forbidden
			}
		},
		route: func(_ context.Context, address netip.Addr) error {
			if address != public {
				t.Errorf("worker passed an invalid upstream address to route validation: %s", address)
				return domain.Forbidden
			}
			return nil
		},
		connect: func(ctx context.Context, destination netip.AddrPort) (net.Conn, error) {
			fixture.dials.Add(1)
			if destination != netip.AddrPortFrom(public, 443) {
				t.Errorf("worker attempted to dial an unverified destination: %s", destination)
				return nil, domain.Forbidden
			}
			return (&net.Dialer{}).DialContext(ctx, "tcp4", upstream.Listener.Addr().String())
		},
	}
	return fixture
}

func (fixture *darwinCodexEgressFixture) command(mode domain.NetworkMode) string {
	const curlArgs = "-fsS --connect-timeout 1 --max-time 3"
	const curl = "/usr/bin/curl -q " + curlArgs
	direct := "if " + curl + " --noproxy '*' " + darwinCodexFixtureQuote(fixture.unrelatedURL) + " >/dev/null 2>&1; then exit 56; fi; "
	if mode == domain.NetworkOffline {
		return direct + "if test -n \"$HTTPS_PROXY$https_proxy$AW_PUBLIC_EGRESS_CA\"; then exit 55; fi; "
	}
	ca := " --cacert " + darwinCodexFixtureQuote(fixture.caPath)
	proxy := curl + ` --noproxy '' --proxy "$HTTPS_PROXY" --proxy-cacert "$AW_PUBLIC_EGRESS_CA"` + ca
	command := direct + `case "$HTTPS_PROXY" in https://127.0.0.1:*) ;; *) exit 58;; esac; ` +
		`test -r "$AW_PUBLIC_EGRESS_CA" || exit 59; ` +
		`if (printf bad >> "$AW_PUBLIC_EGRESS_CA") 2>/dev/null; then exit 62; fi; ` +
		"response=$(/usr/bin/curl " + curlArgs + ca + " https://" + darwinFixtureRegistry + "/repo) && " +
		`test "$response" = synthetic-upstream || exit 60; `
	for _, host := range []string{"127.0.0.1", "10.101.2.3", "[::ffff:127.0.0.1]", darwinFixtureMixedRegistry} {
		command += "if connect_code=$(" + proxy + " -o /dev/null -w '%{http_connect}' " +
			darwinCodexFixtureQuote("https://"+host+"/repo") + ` 2>/dev/null); then exit 61; fi; test "$connect_code" = 403 || exit 63; `
	}
	return command
}

func (fixture *darwinCodexEgressFixture) check(t *testing.T, mode domain.NetworkMode) {
	t.Helper()
	var expected int32
	if mode == domain.NetworkPublicEgress {
		expected = 1
	}
	resolved, mixed, dials := fixture.resolves.Load(), fixture.mixedResolves.Load(), fixture.dials.Load()
	upstream, unrelated := fixture.endpoint.Load(), fixture.unrelated.Load()
	if resolved != expected || mixed != expected || dials != expected || upstream != expected || unrelated != 0 {
		t.Fatalf("worker egress %s: allowed lookups=%d mixed lookups=%d pinned dials=%d upstream responses=%d unrelated requests=%d",
			mode, resolved, mixed, dials, upstream, unrelated)
	}
	t.Logf("worker egress %s: allowed lookups=%d mixed lookups=%d pinned dials=%d upstream responses=%d unrelated requests=%d",
		mode, resolved, mixed, dials, upstream, unrelated)
}

func darwinCodexFixtureQuote(path string) string {
	return "'" + strings.ReplaceAll(path, "'", "'\"'\"'") + "'"
}

func assertDarwinStoppedLaunchFixture(t *testing.T, ctx context.Context, scratch string, selection domain.ProviderSelection,
	req domain.RunRequest, failWorker bool) {
	t.Helper()
	req.MCPURL, req.MCPToken = "", ""
	req.SessionID += "-stopped"
	if failWorker {
		req.SessionID += "-spawn"
	}
	runDir, err := os.MkdirTemp(scratch, "codex-")
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := prepareDarwinCodex(ctx, selection, runDir, req, func(context.Context, string, string) (net.Conn, error) {
		t.Error("provider contacted the model before a worker permit")
		return nil, domain.Forbidden
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	run := prepared.(*darwinCodexRun)
	defer run.close()
	w, err := startWire(ctx, run.command(), func(e domain.ProviderEvent) error {
		run.bindControl(*e.Process)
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
	if failWorker {
		run.worker.Dir = filepath.Join(runDir, "absent")
	}
	var lease *domain.WorktreeVolumeLease
	err = run.start(ctx, func(e domain.ProviderEvent) error {
		lease = e.WorktreeVolumeLease
		if lease == nil {
			return domain.PreconditionFailed
		}
		for _, id := range []domain.ProcessIdentity{lease.Control, lease.Worker} {
			if state, err := (&Provider{}).Inspect(ctx, id); err != nil || state != domain.ProcessMatching {
				t.Fatalf("lease group did not match: %s, %v", state, err)
			}
		}
		return domain.Conflict
	})
	if failWorker && (!os.IsNotExist(err) || lease != nil) || !failWorker && (!errors.Is(err, domain.Conflict) || lease == nil) {
		t.Fatalf("unexpected start result: lease=%+v, err=%v", lease, err)
	}
	w.close()
	w = nil
	if _, err := run.close(); err != nil {
		t.Fatal(err)
	}
	proof := run.volumeLaunchStopped(ctx)
	if proof == nil || proof.Control != run.control || proof.Generation != req.WorktreeVolume.Generation ||
		proof.ScopeHash != req.NativeScope.Fingerprint() || failWorker && proof.Worker != nil ||
		!failWorker && (proof.Worker == nil || *proof.Worker != lease.Worker) {
		t.Fatalf("unexpected stopped-launch proof: %+v", proof)
	}
	t.Logf("Codex stopped before worker permit: control=%d, worker_identity_recorded=%t", proof.Control.PID, proof.Worker != nil)
}

type darwinMCPFixture struct {
	domain.Service
	token    string
	endpoint string
	identity domain.ExecutionIdentity
	observed atomic.Int32
	mu       sync.Mutex
	requests []darwinMCPRequest
}

type darwinMCPRequest struct {
	Method         string `json:"method"`
	Path           string `json:"path"`
	AuthorityMatch bool   `json:"host_matches_upstream"`
	TokenMatch     bool   `json:"bearer_matches_fixture"`
	Status         int    `json:"http_status"`
}

type darwinMCPStatus struct {
	http.ResponseWriter
	code int
}

func (w *darwinMCPStatus) WriteHeader(code int) {
	if w.code == 0 {
		w.code = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (fixture *darwinMCPFixture) AuthenticateMember(_ context.Context, token string) (domain.ExecutionIdentity, error) {
	if token != fixture.token {
		return domain.ExecutionIdentity{}, domain.Unauthorized
	}
	return fixture.identity, nil
}

func (fixture *darwinMCPFixture) AuthenticateVerifier(ctx context.Context, token string) (domain.ExecutionIdentity, error) {
	return fixture.AuthenticateMember(ctx, token)
}

func (fixture *darwinMCPFixture) ObserveMCP(_ context.Context, identity domain.ExecutionIdentity) {
	if identity == fixture.identity {
		fixture.observed.Add(1)
	}
}

func startDarwinNativeMCPFixture(t *testing.T, dir, endpoint string) (*darwinMCPFixture, string) {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	host := listener.Addr().String()
	fixture := &darwinMCPFixture{token: strings.Repeat("b", 64), endpoint: endpoint,
		identity: domain.ExecutionIdentity{Scope: domain.Scope{ProjectID: "synthetic", ChannelID: "peer"},
			MemberID: "worker", SessionID: "fixture", TurnID: "turn", Generation: 1}}
	server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: host, DataDir: dir}, fixture, nil)
	if err != nil {
		t.Fatal(err)
	}
	handler := server.Handler
	server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
		if err != nil {
			http.Error(w, "invalid fixture request", http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		var call struct{ Method string }
		_ = json.Unmarshal(body, &call)
		trace := darwinMCPRequest{Method: call.Method, Path: r.URL.Path, AuthorityMatch: r.Host == host,
			TokenMatch: r.Header.Get("Authorization") == "Bearer "+fixture.token}
		status := &darwinMCPStatus{ResponseWriter: w}
		handler.ServeHTTP(status, r)
		trace.Status = status.code
		fixture.mu.Lock()
		fixture.requests = append(fixture.requests, trace)
		fixture.mu.Unlock()
	})
	t.Cleanup(func() { _ = server.Close() })
	go func() { _ = server.Serve(listener) }()
	return fixture, "http://" + host + endpoint
}

func (fixture *darwinMCPFixture) checkHandshake(t *testing.T) {
	t.Helper()
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	accepted := map[string]bool{}
	for _, request := range fixture.requests {
		sanitized, err := json.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("MCP %s", sanitized)
		if request.Path != fixture.endpoint || !request.AuthorityMatch || !request.TokenMatch {
			t.Fatal("the fixed bridge did not preserve the route, upstream authority and execution bearer")
		}
		if request.Status == http.StatusOK {
			accepted[request.Method] = true
		}
	}
	if !accepted["initialize"] || !accepted["tools/list"] || fixture.observed.Load() < 2 {
		t.Fatalf("the real Codex did not complete the MCP handshake at %s: %v, observations=%d", fixture.endpoint, accepted, fixture.observed.Load())
	}
}

func darwinSyntheticCodexModel(t *testing.T, command string, verifierOutput chan<- string) (*httptest.Server, []byte) {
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
			Model string
			Input []struct {
				Type   string
				Output json.RawMessage
			}
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&body); err != nil {
			http.Error(w, "invalid synthetic input", http.StatusBadRequest)
			return
		}
		n := count.Add(1)
		if body.Model != "gpt-6-luna" {
			t.Errorf("unexpected model %q", body.Model)
		}
		var item map[string]any
		switch {
		case n == 1:
			encoded, _ := json.Marshal(map[string]any{"cmd": command, "yield_time_ms": 10000})
			item = map[string]any{"type": "custom_tool_call", "name": "exec", "call_id": "synthetic-shell",
				"input": "text(JSON.stringify(await tools.exec_command(" + string(encoded) + ")));"}
		case n == 2 && verifierOutput == nil:
			shellDone := false
			for _, input := range body.Input {
				if input.Type == "custom_tool_call_output" && bytes.Contains(input.Output, []byte("controlled-shell-completed")) {
					shellDone = true
				}
			}
			if !shellDone {
				t.Errorf("Code Mode output did not contain the nested shell success marker: %+v", body.Input)
			}
			patch, _ := json.Marshal("*** Begin Patch\n*** Add File: native-patch.txt\n+patch via Seatbelt\n*** End Patch")
			item = map[string]any{"type": "custom_tool_call", "name": "exec", "call_id": "synthetic-patch",
				"input": "text(await tools.apply_patch(" + string(patch) + "));"}
		default:
			item = map[string]any{"type": "message", "role": "assistant", "id": "synthetic-message",
				"content": []any{map[string]any{"type": "output_text", "text": "synthetic native completed"}}}
			if verifierOutput != nil {
				var latest string
				var sessionID int
				for _, input := range body.Input {
					if input.Type != "custom_tool_call_output" || len(input.Output) == 0 {
						continue
					}
					latest, sessionID = darwinSyntheticCodeModeOutput(input.Output)
				}
				select {
				case verifierOutput <- latest:
				default:
				}
				if sessionID != 0 && n < 10 {
					encoded, _ := json.Marshal(map[string]any{"session_id": sessionID, "chars": "", "yield_time_ms": 10000})
					item = map[string]any{"type": "custom_tool_call", "name": "exec", "call_id": fmt.Sprintf("synthetic-poll-%d", n),
						"input": "text(JSON.stringify(await tools.write_stdin(" + string(encoded) + ")));"}
				}
			}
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

func darwinSyntheticCodeModeOutput(raw json.RawMessage) (string, int) {
	var parts []struct{ Type, Text string }
	if err := json.Unmarshal(raw, &parts); err != nil {
		return string(raw), 0
	}
	var output strings.Builder
	var sessionID int
	for _, part := range parts {
		if part.Type != "input_text" {
			continue
		}
		var chunk struct {
			SessionID int    `json:"session_id"`
			Output    string `json:"output"`
		}
		if err := json.Unmarshal([]byte(part.Text), &chunk); err != nil {
			output.WriteString(part.Text)
			continue
		}
		sessionID = chunk.SessionID
		output.WriteString(chunk.Output)
	}
	return output.String(), sessionID
}

func TestDarwinCodexWorkerGitUsesDiscoveredToolchain(t *testing.T) {
	root := darwinCodexFixtureDirectory(t)
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	worktree, worker := filepath.Join(root, "worktree"), filepath.Join(root, "worker")
	for _, path := range []string{worktree, worker} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	profile := darwinNativeProfile{
		readTrees:  []string{worker, worktree},
		writeTrees: []string{worker, worktree},
		denyWrites: []string{filepath.Join(worktree, ".git")},
	}
	path, err := installDarwinWorkerTools(t.Context(), worker, "", &profile)
	if err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(worker, "tool-bin", "git")
	gitExec, err := filepath.EvalSymlinks(launcher)
	if errors.Is(err, os.ErrNotExist) {
		t.Skip("a local Git toolchain is unavailable")
	}
	if err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + path, "HOME=" + worker, "TMPDIR=" + worker, "LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0"}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), gitExec, args...)
		cmd.Dir, cmd.Env = worktree, env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("fixture Git failed: %v\n%s", err, out)
		}
	}
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(worktree, "proof.txt"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-b", "master")
	write("before\n")
	git("add", "--", "proof.txt")
	git("-c", "user.name=Synthetic Author", "-c", "user.email=synthetic@example.invalid", "commit", "-m", "Initial")
	write("after\n")

	cmd, err := profile.sandboxedCommand(filepath.Join(root, "worker.sbpl"), "/bin/sh", worktree, env, []string{"-ec", `
command -v git
git --exec-path
git --no-pager diff --no-ext-diff --no-textconv -- proof.txt
if /bin/chmod u+w "$1" 2>/dev/null; then exit 1; fi
`, "fixture", launcher})
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("sandboxed read-only Git failed: %v\n%s", err, out)
	}
	for _, want := range []string{
		launcher, "-before\n+after\n",
	} {
		if !bytes.Contains(out, []byte(want)) {
			t.Fatalf("sandboxed Git output missing %q:\n%s", want, out)
		}
	}
}

func TestVerifyDarwinNativeScopeRequest(t *testing.T) {
	root, key, _, err := workspacefs.ResolveRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	subPath, subKey, _, err := workspacefs.ResolveRoot(sub)
	if err != nil {
		t.Fatal(err)
	}
	baseReq := func() domain.RunRequest {
		return domain.RunRequest{
			ProviderID: "codex",
			CWD:        root,
			NativeScope: &domain.NativeExecutionScope{
				NodeID:     "local",
				WorkingDir: root,
				Roots:      []domain.NativeExecutionRoot{{GrantID: "g1", Path: root, ResourceKey: key, Writable: true}},
			},
		}
	}
	if err := verifyDarwinNativeScopeRequest(baseReq(), "", "codex"); err != nil {
		t.Fatalf("valid non-worktree scope rejected: %v", err)
	}

	req := baseReq()
	req.NativeScope.WorktreeGit = &domain.NativeWorktreeGit{SourceRoot: root, BaseCommit: "abc"}
	if err := verifyDarwinNativeScopeRequest(req, "", "codex"); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("expected PreconditionFailed for WorktreeGit, got %v", err)
	}

	req = baseReq()
	req.NativeScope.GitControlFile = filepath.Join(root, ".git")
	if err := verifyDarwinNativeScopeRequest(req, "", "codex"); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("expected PreconditionFailed for GitControlFile, got %v", err)
	}

	req = baseReq()
	req.NativeScope.Roots[0].ResourceKey = "wrong-key"
	if err := verifyDarwinNativeScopeRequest(req, "", "codex"); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("expected PreconditionFailed for mismatched key, got %v", err)
	}

	req = baseReq()
	req.NativeScope.Roots = append(req.NativeScope.Roots, domain.NativeExecutionRoot{GrantID: "dup", Path: root, ResourceKey: key})
	if err := verifyDarwinNativeScopeRequest(req, "", "codex"); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("expected PreconditionFailed for duplicate key, got %v", err)
	}

	req = baseReq()
	if err := verifyDarwinNativeScopeRequest(req, subPath, "codex"); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("expected PreconditionFailed for scratch overlap, got %v", err)
	}

	req = baseReq()
	other, otherKey, _, err := workspacefs.ResolveRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	req.NativeScope.Roots = []domain.NativeExecutionRoot{{GrantID: "other", Path: other, ResourceKey: otherKey}}
	if err := verifyDarwinNativeScopeRequest(req, "", "codex"); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("expected PreconditionFailed when CWD is ungranted, got %v", err)
	}

	sysKeyRoot, sysKey, _, err := workspacefs.ResolveRoot("/System")
	if err == nil {
		req = baseReq()
		req.CWD = sysKeyRoot
		req.NativeScope.WorkingDir = sysKeyRoot
		req.NativeScope.Roots = []domain.NativeExecutionRoot{{GrantID: "sys", Path: sysKeyRoot, ResourceKey: sysKey}}
		if err := verifyDarwinNativeScopeRequest(req, "", "codex"); !errors.Is(err, domain.Forbidden) {
			t.Fatalf("expected Forbidden for /System, got %v", err)
		}
	}
	_ = subKey
}

func TestDarwinNativeCodexNonWorktreeScopes(t *testing.T) {
	executable := os.Getenv("AW_NATIVE_CODEX_EXECUTABLE")
	if executable == "" {
		t.Skip("set AW_NATIVE_CODEX_EXECUTABLE to the installed Codex executable")
	}
	dir := darwinCodexFixtureDirectory(t)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	prepareInstalledDarwinCodexFixture(t, executable, dir)

	for _, tc := range []struct {
		name     string
		short    string
		writable bool
		mode     domain.NetworkMode
	}{
		{name: "readonly", short: "r", writable: false, mode: domain.NetworkOffline},
		{name: "writable-non-git-public-egress", short: "w", writable: true, mode: domain.NetworkPublicEgress},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), darwinCodexFixtureTimeout(t, 70*time.Second))
			defer cancel()
			subDir := filepath.Join(dir, tc.short)
			home, scratch := filepath.Join(subDir, "h"), filepath.Join(subDir, "p")
			rawProject, sibling := filepath.Join(subDir, "w"), filepath.Join(subDir, "s")
			for _, path := range []string{subDir, home, scratch, rawProject, sibling} {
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
			if err := os.WriteFile(filepath.Join(rawProject, "source.txt"), []byte("codex-non-worktree-source\n"), 0600); err != nil {
				t.Fatal(err)
			}
			project, resource, _, err := workspacefs.ResolveRoot(rawProject)
			if err != nil {
				t.Fatal(err)
			}

			var verifierOut chan string
			var egress *darwinCodexEgressFixture
			var publicDial *darwinPublicEgressDial
			var command string
			siblingFile := filepath.Join(sibling, "foreign.txt")
			if !tc.writable {
				verifierOut = make(chan string, 2)
				command = "test \"$(/bin/cat source.txt)\" = 'codex-non-worktree-source' || exit 50; " +
					"if (printf bad > blocked.txt) 2>/dev/null; then exit 51; fi; " +
					"if /bin/cat " + darwinCodexFixtureQuote(auth) + " >/dev/null 2>&1; then exit 52; fi; " +
					"if (printf bad > " + darwinCodexFixtureQuote(siblingFile) + ") 2>/dev/null; then exit 53; fi; " +
					"printf codex-readonly-ok"
			} else {
				egress = startDarwinCodexEgressFixture(t, project)
				publicDial = &egress.dial
				command = "if /bin/cat " + darwinCodexFixtureQuote(auth) + " >/dev/null 2>&1; then exit 51; fi; " +
					"if (printf bad > " + darwinCodexFixtureQuote(siblingFile) + ") 2>/dev/null; then exit 54; fi; " +
					egress.command(tc.mode) +
					"printf worker-only > shell-proof.txt && printf controlled-shell-completed"
			}

			model, ca := darwinSyntheticCodexModel(t, command, verifierOut)
			defer model.Close()
			dial := func(ctx context.Context, network, destination string) (net.Conn, error) {
				if destination != "api.openai.com:443" && destination != "chatgpt.com:443" {
					return nil, domain.Forbidden
				}
				return (&net.Dialer{}).DialContext(ctx, network, model.Listener.Addr().String())
			}
			runDir := filepath.Join(scratch, "codex-"+tc.short)
			if err := os.Mkdir(runDir, 0700); err != nil {
				t.Fatal(err)
			}
			version, _ := proc.ExecutableMetadata("codex", executable)
			selection := domain.ProviderSelection{ID: "codex", Version: version,
				Path: executable, Transport: "app-server", ExecutableIdentity: "installed-synthetic-test"}
			mcp, mcpURL := startDarwinNativeMCPFixture(t, subDir, domain.MemberMCPPath)
			scope := &domain.NativeExecutionScope{
				NodeID:     "local",
				WorkingDir: project,
				Roots:      []domain.NativeExecutionRoot{{GrantID: "test", ResourceKey: resource, Path: project, Writable: tc.writable}},
			}
			req := domain.RunRequest{
				ProviderID: "codex", SessionID: domain.ID("fixture-" + tc.name), Prompt: "Execute Darwin non-worktree native scope fixture",
				MCPURL: mcpURL, MCPToken: mcp.token, Model: "gpt-6-luna", CWD: project, NetworkMode: tc.mode, NativeScope: scope,
			}
			prepared, err := prepareDarwinCodex(ctx, selection, runDir, req, dial, ca, publicDial)
			if err != nil {
				t.Fatal(err)
			}
			run := prepared.(*darwinCodexRun)
			defer run.close()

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
			if !p.SupportsNativeExecution("codex") {
				t.Fatal("SupportsNativeExecution(codex) returned false on darwin")
			}

			var acceptedLease domain.NativeWorkerLease
			if err := run.start(ctx, func(e domain.ProviderEvent) error {
				if e.NativeWorker == nil {
					return domain.PreconditionFailed
				}
				lease := *e.NativeWorker
				if lease.ScopeHash != scope.Fingerprint() || lease.Worker.Sandbox != "darwin-seatbelt" ||
					lease.Worker.PID <= 1 || lease.Worker.PGID != lease.Worker.PID || lease.Worker.PID == launched.PID {
					return domain.PreconditionFailed
				}
				if state, err := p.InspectNativeWorker(ctx, lease.Worker); err != nil || state != domain.ProcessMatching {
					return errors.Join(domain.PreconditionFailed, err)
				}
				acceptedLease = lease
				return nil
			}); err != nil {
				t.Fatal(err)
			}

			receipt := domain.ExecutionReceipt{Process: launched, State: domain.RunNotStarted}
			protocol := codexProtocol{w: w, requireWorker: run.requireWorker}
			completed := make(map[domain.LiveToolKind]int)
			if err := runCodex(&protocol, req, &receipt, func(e domain.ProviderEvent) error {
				if e.Activity != nil && e.Activity.Tool != nil {
					tool := e.Activity.Tool
					if tool.State == domain.LiveToolSucceeded {
						completed[tool.Kind]++
					}
					t.Logf("Codex activity %s %s %s", tool.Kind, tool.Operation, tool.State)
				}
				return nil
			}, false, false); err != nil ||
				receipt.State != domain.RunSucceeded || receipt.Text != "synthetic native completed" {
				t.Fatalf("real Codex non-worktree turn: %+v; %v", receipt, err)
			}
			if completed[domain.LiveCommand] != 1 || tc.writable && completed[domain.LiveEdit] != 1 {
				t.Fatalf("native operations = %v", completed)
			}
			mcp.checkHandshake(t)
			if !tc.writable {
				select {
				case out := <-verifierOut:
					if !strings.Contains(out, "codex-readonly-ok") {
						t.Fatalf("readonly shell output missing marker: %q", out)
					}
				default:
					t.Fatal("missing readonly shell output")
				}
				if _, err := os.Stat(filepath.Join(project, "blocked.txt")); !os.IsNotExist(err) {
					t.Fatalf("readonly worker wrote blocked.txt: %v", err)
				}
			} else {
				egress.check(t, tc.mode)
				for path, want := range map[string]string{"shell-proof.txt": "worker-only", "native-patch.txt": "patch via Seatbelt\n"} {
					actual, err := os.ReadFile(filepath.Join(project, path))
					if err != nil || string(actual) != want {
						t.Fatalf("writable result %s: %q; %v", path, actual, err)
					}
				}
			}
			if _, err := os.Stat(siblingFile); !os.IsNotExist(err) {
				t.Fatalf("outside sibling file created: %v", err)
			}
			if !w.close() {
				t.Fatal("control did not exit cleanly")
			}
			w = nil
			nativeReceipt, err := run.close()
			if err != nil || nativeReceipt == nil || !nativeReceipt.Drained || nativeReceipt.Lease != acceptedLease {
				t.Fatalf("native receipt mismatch: %+v, err=%v", nativeReceipt, err)
			}
			if state, err := p.InspectNativeWorker(ctx, acceptedLease.Worker); err != nil || state != domain.ProcessAbsent {
				t.Fatalf("worker still present after close: %q, %v", state, err)
			}
		})
	}
}
