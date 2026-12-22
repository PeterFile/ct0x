package provider

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"

	"agentworkspace/internal/domain"
)

func TestProviderSupportsNativeExecutionAndDarwinInspect(t *testing.T) {
	p := testRegistry(t, nil, t.TempDir())
	for _, id := range []string{"codex", "pi", "claude", "opencode"} {
		root := t.TempDir()
		assertRetiredLaunchRejected(t, p, domain.RunRequest{
			ProviderID: id, SessionID: "fixture", ClaimToken: "fixture", Prompt: "test", CWD: root,
			NativeScope: &domain.NativeExecutionScope{WorkingDir: root, Roots: []domain.NativeExecutionRoot{{Path: root}}},
		})
	}
	if runtime.GOOS != "darwin" {
		return
	}

	ctx := context.Background()
	cmd := exec.Command("/bin/sleep", "30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	childClosed := false
	defer func() {
		if !childClosed && cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()

	procID, err := identify(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	seatbeltID := domain.NativeWorkerIdentity{
		PID:       procID.PID,
		PGID:      procID.PGID,
		StartedAt: procID.StartedAt,
		BootID:    procID.BootID,
		Sandbox:   "darwin-seatbelt",
	}
	if state, err := p.InspectNativeWorker(ctx, seatbeltID); err != nil || state != domain.ProcessMatching {
		t.Fatalf("live darwin-seatbelt worker: state=%q, err=%v", state, err)
	}

	for _, bad := range []domain.NativeWorkerIdentity{
		func() domain.NativeWorkerIdentity {
			x := seatbeltID
			x.LandlockABI = 4
			return x
		}(),
		func() domain.NativeWorkerIdentity {
			x := seatbeltID
			x.PGID = x.PID + 1
			return x
		}(),
		func() domain.NativeWorkerIdentity {
			x := seatbeltID
			x.PIDNamespace = "ns"
			return x
		}(),
		func() domain.NativeWorkerIdentity {
			x := seatbeltID
			x.Sandbox = "unknown"
			return x
		}(),
	} {
		if state, err := p.InspectNativeWorker(ctx, bad); err != nil || state != domain.ProcessMismatch {
			t.Fatalf("invalid identity %+v: state=%q, err=%v", bad, state, err)
		}
	}

	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	childClosed = true

	if state, err := p.InspectNativeWorker(ctx, seatbeltID); err != nil || state != domain.ProcessAbsent {
		t.Fatalf("exited darwin-seatbelt worker: state=%q, err=%v", state, err)
	}
	if dir, err := os.Getwd(); err == nil && filepath.Clean(dir) == "" {
		t.Fatal("unexpected empty cwd")
	}
}
