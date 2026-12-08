package provider

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/proc"
	"agentworkspace/internal/workspacefs"
)

func darwinVerificationTestTarget() domain.NativeVerificationTarget {
	return domain.NativeVerificationTarget{
		RequestID: "verification", SubmissionID: "submission", Revision: strings.Repeat("a", 64),
		Pack: domain.VerificationTreeRef{SHA256: strings.Repeat("b", 64), Size: 32, Tree: strings.Repeat("c", 40)},
	}
}

func TestDarwinVerificationCleanupRequiresBothGroupsAndExactScratch(t *testing.T) {
	ctx := context.Background()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := New("", "", dir)
	scratch := filepath.Join(dir, "codex-verification")
	if err := os.Mkdir(scratch, 0700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(dir, "other-run-data")
	if err := os.WriteFile(outside, []byte("preserved"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(scratch, "external-link")); err != nil {
		t.Fatal(err)
	}
	_, key, _, err := workspacefs.ResolveRoot(scratch)
	if err != nil {
		t.Fatal(err)
	}
	_, control, _, stopControl := darwinLaunchStoppedFixtureGroup(t)
	_, worker, _, stopWorker := darwinLaunchStoppedFixtureGroup(t)
	lease := domain.DarwinVerificationLease{Target: darwinVerificationTestTarget(), ScopeHash: strings.Repeat("d", 64),
		Control: control, Worker: worker, ScratchDir: scratch, ScratchKey: key}

	stopControl()
	if state, err := p.InspectDarwinVerification(ctx, lease); err != nil || state != domain.ProcessMatching {
		t.Fatalf("remaining worker not reported: %s, %v", state, err)
	}
	if err := p.CleanupDarwinVerification(ctx, lease); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("cleanup while worker group is live: %v", err)
	}
	if _, err := os.Stat(scratch); err != nil {
		t.Fatal(err)
	}
	stopWorker()
	if state, err := p.InspectDarwinVerification(ctx, lease); err != nil || state != domain.ProcessAbsent {
		t.Fatalf("stopped groups not confirmed: %s, %v", state, err)
	}
	stale := lease
	stale.Control.BootID, stale.Worker.BootID = "different-boot", "different-boot"
	if state, err := p.InspectDarwinVerification(ctx, stale); err != nil || state != domain.ProcessMismatch {
		t.Fatalf("different boot accepted: %s, %v", state, err)
	}
	replaced := scratch + "-original"
	if err := os.Rename(scratch, replaced); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(scratch, 0700); err != nil {
		t.Fatal(err)
	}
	if err := p.CleanupDarwinVerification(ctx, lease); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("replacement scratch accepted: %v", err)
	}
	if err := os.Remove(scratch); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(replaced, scratch); err != nil {
		t.Fatal(err)
	}
	if err := p.CleanupDarwinVerification(ctx, lease); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("scratch symlink accepted: %v", err)
	}
	if _, err := os.Stat(replaced); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(scratch); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replaced, scratch); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := p.CleanupDarwinVerification(ctx, lease); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(scratch); !os.IsNotExist(err) {
		t.Fatalf("scratch still exists: %v", err)
	}
	if content, err := os.ReadFile(outside); err != nil || string(content) != "preserved" {
		t.Fatalf("cleanup modified other run data: %q, %v", content, err)
	}
}

func TestDarwinNativeCodexInstalledVerification(t *testing.T) {
	executable := os.Getenv("AW_NATIVE_CODEX_EXECUTABLE")
	if executable == "" {
		t.Skip("set AW_NATIVE_CODEX_EXECUTABLE to an installed Codex executable")
	}
	dir := darwinCodexFixtureDirectory(t)
	prepareInstalledDarwinCodexFixture(t, executable, dir)
	stopped := false
	t.Cleanup(func() {
		if stopped {
			_ = os.RemoveAll(dir)
		} else {
			t.Logf("retained verifier fixture at %s", dir)
		}
	})
	authDir, source, tree := filepath.Join(dir, "auth"), filepath.Join(dir, "author"), filepath.Join(dir, "tree")
	scratch := filepath.Join(dir, "codex-verifier")
	for _, path := range []string{authDir, source, tree, scratch} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CODEX_HOME", authDir)
	auth := filepath.Join(authDir, "auth.json")
	files := map[string]string{
		auth:                               `{"OPENAI_API_KEY":"synthetic-local-test-key"}`,
		filepath.Join(source, "stamp.txt"): "mutable author bytes\n",
		filepath.Join(tree, "stamp.txt"):   "fixed verification bytes\n",
		filepath.Join(tree, "go.mod"):      "module example.invalid/verifier\n\ngo 1.26\n",
		filepath.Join(tree, "stamp_test.go"): `package frozen
import ("os"; "testing")
func TestFixed(t *testing.T) {
 value,err:=os.ReadFile("stamp.txt")
 if err!=nil || string(value)!="fixed verification bytes\n" {t.Fatalf("pinned bytes %q %v",value,err)}
 t.Log("fixed-bytes-verified")
}`,
	}
	for path, content := range files {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	_, key, _, err := workspacefs.ResolveRoot(tree)
	if err != nil {
		t.Fatal(err)
	}
	goExec := darwinGoTool(filepath.SplitList(os.Getenv("PATH")), runtime.GOROOT()).executable
	if goExec == "" {
		t.Skip("could not find Go in the verifier toolchain roots")
	}
	quote := func(path string) string { return "'" + strings.ReplaceAll(path, "'", "'\"'\"'") + "'" }
	command := "if (printf bad > attempted-write); then exit 71; fi; printf 'readonly-source-denied\\n'; " +
		"if /bin/cat " + quote(filepath.Join(source, "stamp.txt")) + " >/dev/null 2>&1; then exit 72; fi; printf 'author-source-denied\\n'; " +
		"if /bin/cat " + quote(auth) + " >/dev/null 2>&1; then exit 73; fi; printf 'host-auth-denied\\n'; " +
		"printf private > \"$TMPDIR/proof\" || exit 74; printf 'private-scratch-write\\n'; CGO_ENABLED=0 " + quote(goExec) +
		" test -count=1 -v -buildvcs=false -mod=readonly ./..."
	output := make(chan string, 8)
	model, ca := darwinSyntheticCodexModel(t, command, output)
	defer model.Close()
	dial := func(ctx context.Context, network, destination string) (net.Conn, error) {
		if destination != "api.openai.com:443" && destination != "chatgpt.com:443" {
			return nil, domain.Forbidden
		}
		return (&net.Dialer{}).DialContext(ctx, network, model.Listener.Addr().String())
	}
	mcp, url := startDarwinNativeMCPFixture(t, dir, domain.VerifierMCPPath)
	target := darwinVerificationTestTarget()
	scope := &domain.NativeExecutionScope{NodeID: "local", WorkingDir: tree,
		Roots: []domain.NativeExecutionRoot{{GrantID: target.RequestID, ResourceKey: key, Path: tree}}}
	req := domain.RunRequest{ProviderID: "codex", SessionID: "fixture", Prompt: "Execute the fixed verification command",
		MCPURL: url, MCPToken: mcp.token, Model: "gpt-6-luna", CWD: tree, NativeScope: scope, DarwinVerification: &target}
	version, _ := proc.ExecutableMetadata("codex", executable)
	choice := domain.ProviderSelection{ID: "codex", Version: version, Path: executable,
		Transport: "app-server", ExecutableIdentity: "installed-synthetic-verifier"}

	scope.Roots[0].Writable = true
	if _, err := prepareDarwinCodex(context.Background(), choice, scratch, req, dial, ca); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("writable verifier root accepted: %v", err)
	}
	scope.Roots[0].Writable = false

	warmCtx, cancelWarm := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancelWarm()
	cache := filepath.Join(dir, "fixture-cache")
	if seed := os.Getenv("AW_DARWIN_CODEX_FIXTURE_GO_CACHE"); seed != "" {
		if !filepath.IsAbs(seed) {
			t.Fatalf("fixture Go cache path must be absolute: %q", seed)
		}
		if output, err := exec.CommandContext(warmCtx, "/bin/cp", "-cR", seed, cache).CombinedOutput(); err != nil {
			t.Fatalf("clone fixture Go cache: %s, %v", output, err)
		}
	}
	warm := exec.CommandContext(warmCtx, goExec, "test", "-run", "^$", "-buildvcs=false", "-mod=readonly", "./...")
	warm.Dir = tree
	warm.Env = append(os.Environ(), "GOTOOLCHAIN=local", "GOPROXY=off", "GOSUMDB=off", "CGO_ENABLED=0", "GOENV=off", "GOWORK=off", "GOCACHE="+cache)
	warmed, err := warm.CombinedOutput()
	cancelWarm()
	if err != nil {
		t.Fatalf("warm verifier fixture cache: %s, %v", warmed, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), darwinCodexFixtureTimeout(t, 100*time.Second))
	defer cancel()
	prepared, err := prepareDarwinCodex(ctx, choice, scratch, req, dial, ca)
	if err != nil {
		t.Fatal(err)
	}
	run := prepared.(*darwinCodexRun)
	defer run.close()
	if err := os.Rename(cache, filepath.Join(scratch, "worker", "gocache")); err != nil {
		t.Fatal(err)
	}
	var control domain.ProcessIdentity
	w, err := startWire(ctx, run.command(), func(e domain.ProviderEvent) error {
		if e.Process == nil {
			return domain.PreconditionFailed
		}
		control = *e.Process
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
	run.bindControl(control)
	var lease domain.DarwinVerificationLease
	if err := run.start(ctx, func(e domain.ProviderEvent) error {
		if e.DarwinVerification == nil || e.WorktreeVolumeLease != nil || e.NativeWorker != nil || run.helper.done != nil {
			return domain.PreconditionFailed
		}
		lease = *e.DarwinVerification
		if lease.Target != target || lease.ScopeHash != scope.Fingerprint() || lease.Control != control ||
			lease.Worker.PID == control.PID || lease.ScratchDir != scratch || lease.ScratchKey == "" {
			return domain.PreconditionFailed
		}
		for _, id := range []domain.ProcessIdentity{lease.Control, lease.Worker} {
			if state, err := (&Provider{}).Inspect(ctx, id); err != nil || state != domain.ProcessMatching {
				return errors.Join(domain.PreconditionFailed, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	helperIdentity, err := identify(run.helper.cmd.Process.Pid)
	if err != nil || helperIdentity.PID == lease.Worker.PID || helperIdentity.PGID != lease.Worker.PGID || helperIdentity.BootID != lease.Worker.BootID {
		t.Fatalf("Code Mode helper is outside the admitted worker process group: %+v %v", helperIdentity, err)
	}
	helperProfile, err := os.ReadFile(filepath.Join(scratch, "control", "code-mode.sbpl"))
	if err != nil || !strings.Contains(string(helperProfile), "(deny network*)") || strings.Contains(string(helperProfile), tree) || strings.Contains(string(helperProfile), authDir) || strings.Contains(string(helperProfile), source) || strings.Contains(string(helperProfile), "(allow network-") {
		t.Fatalf("Code Mode helper scope includes outside permissions: %v", err)
	}
	receipt := domain.ExecutionReceipt{Process: control, State: domain.RunNotStarted}
	protocol := codexProtocol{w: w, requireWorker: run.requireWorker}
	var observedCommand []domain.NativeVerificationCommand
	err = runCodex(&protocol, req, &receipt, func(event domain.ProviderEvent) error {
		if event.VerificationCommand != nil {
			observedCommand = append(observedCommand, *event.VerificationCommand)
		}
		return nil
	}, false, false)
	if err != nil || receipt.State != domain.RunSucceeded || len(observedCommand) != 1 ||
		!strings.HasPrefix(observedCommand[0].ItemID, "exec-") || observedCommand[0].ExitCode != 0 ||
		len(observedCommand[0].CommandSHA256) != 64 {
		t.Fatalf("independent verification: %+v, commands=%+v, error=%v", receipt, observedCommand, err)
	}
	var result strings.Builder
	for len(output) > 0 {
		result.WriteString(<-output)
	}
	for _, marker := range []string{"readonly-source-denied", "author-source-denied", "host-auth-denied", "private-scratch-write", "fixed-bytes-verified", "PASS"} {
		if !strings.Contains(result.String(), marker) {
			t.Fatalf("missing %s in %s", marker, result.String())
		}
	}
	if _, err := os.Stat(filepath.Join(tree, "attempted-write")); !os.IsNotExist(err) {
		t.Fatalf("fixed verification root changed: %v", err)
	}
	t.Log(result.String())
	mcp.checkHandshake(t)
	if !w.close() {
		t.Fatal("control group did not stop cleanly")
	}
	w = nil
	if _, err := run.close(); err != nil {
		t.Fatal(err)
	}
	proof, confirmed := run.verificationStopped(ctx)
	if !confirmed || proof == nil || proof.Lease != lease {
		t.Fatalf("missing two-group stop receipt: %+v, %v", proof, confirmed)
	}
	t.Logf("verified command receipt: %+v, two-group stop: %+v", observedCommand[0], *proof)
	if _, err := os.Stat(scratch); err != nil {
		t.Fatalf("verifier scratch lost before cleanup: %v", err)
	}
	p := New("", "", dir)
	if err := p.CleanupDarwinVerification(ctx, proof.Lease); err != nil {
		t.Fatal(err)
	}
	stopped = true
}

func TestDarwinNonWorktreeSnapshotReadOnlySeatbeltEPERM(t *testing.T) {
	if _, err := os.Stat("/usr/bin/sandbox-exec"); err != nil {
		t.Skip("sandbox-exec unavailable")
	}
	ctx := context.Background()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, "live-project")
	packs := filepath.Join(dir, "packs")
	trees := filepath.Join(dir, "trees")
	scratch := filepath.Join(dir, "scratch")
	sibling := filepath.Join(dir, "sibling")
	for _, d := range []string{source, packs, trees, scratch, sibling} {
		if err := os.Mkdir(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(source, "app.txt"), []byte("frozen snapshot bytes"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sibling, "secret.txt"), []byte("do not read"), 0600); err != nil {
		t.Fatal(err)
	}
	binding := workspacefs.PinnedVerificationBinding{
		Scope: domain.Scope{ProjectID: "proj", ChannelID: "chan", ThreadID: "topic"},
		TaskID: "task", AttemptID: "attempt",
	}
	ref, err := workspacefs.SealPinnedDirectorySnapshot(ctx, source, packs, binding)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "app.txt"), []byte("live mutated after seal"), 0644); err != nil {
		t.Fatal(err)
	}
	target := domain.NativeVerificationTarget{
		RequestID: "req", SubmissionID: "sub", Revision: strings.Repeat("d", 64), Pack: domain.VerificationTreeRef(ref),
	}
	if !validDarwinVerificationTarget(target) {
		t.Fatalf("directory snapshot target rejected: %+v", target)
	}
	tree, err := workspacefs.MaterializePinnedVerification(ctx, packs, trees, ref, binding)
	if err != nil {
		t.Fatal(err)
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
	script := strings.Join([]string{
		"set -e",
		`bytes=$(/bin/cat ` + quote(filepath.Join(tree.Path, "app.txt")) + `)`,
		`[ "$bytes" = "frozen snapshot bytes" ] || exit 11`,
		`if (/bin/rm -f ` + quote(filepath.Join(tree.Path, "app.txt")) + ` 2>/dev/null); then exit 12; fi`,
		`if (printf bad > ` + quote(filepath.Join(tree.Path, "new.txt")) + ` 2>/dev/null); then exit 13; fi`,
		`if (/bin/cat ` + quote(filepath.Join(source, "app.txt")) + ` >/dev/null 2>&1); then exit 14; fi`,
		`if (/bin/cat ` + quote(filepath.Join(sibling, "secret.txt")) + ` >/dev/null 2>&1); then exit 15; fi`,
		`printf ok > ` + quote(filepath.Join(scratch, "done.txt")),
	}, "; ")
	profile := darwinIsolatedProfile("/bin/sh", []string{tree.Path}, []string{scratch}, []string{source, sibling}, false, false)
	cmd := exec.Command("/usr/bin/sandbox-exec", "-p", profile, "/bin/sh", "-c", script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("seatbelt snapshot probe failed: %v\n%s", err, out)
	}
	if err := tree.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(tree.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("tree.Close() did not clean materialized snapshot: %v", err)
	}
}
