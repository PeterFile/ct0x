package provider

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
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

func TestDarwinVerificationCannotUseMemberMCP(t *testing.T) {
	discoveryHome(t)
	p := New(fixture(t, "pi", "ok"), fixture(t, "codex", "ok"), t.TempDir())
	for _, id := range []string{"pi", "codex"} {
		t.Run(id, func(t *testing.T) {
			target := darwinVerificationTestTarget()
			tree, key, _, err := workspacefs.ResolveRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			req := domain.RunRequest{ProviderID: id, SessionID: "fixture", CWD: tree, Prompt: "only new input",
				MCPURL: fixtureMCPURL, MCPToken: fixtureClaim, ClaimToken: fixtureClaim, DarwinVerification: &target,
				NativeScope: &domain.NativeExecutionScope{NodeID: "local", WorkingDir: tree, Roots: []domain.NativeExecutionRoot{
					{GrantID: target.RequestID, Path: tree, ResourceKey: key},
				}}}
			got, err := p.Run(t.Context(), req, func(domain.ProviderEvent) error {
				t.Error("retired request reached the worker launch gate")
				return nil
			})
			if !errors.Is(err, domain.Invalid) || got.State != domain.RunNotStarted || got.Process.PID != 0 {
				t.Fatalf("retired request used the member route: state=%s, error=%v", got.State, err)
			}
		})
	}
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
		Scope:  domain.Scope{ProjectID: "proj", ChannelID: "chan"},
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
