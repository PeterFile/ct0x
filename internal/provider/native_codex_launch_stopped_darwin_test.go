package provider

import (
	"context"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"

	"agentworkspace/internal/domain"
)

func TestDarwinNativeCodexLaunchStopped(t *testing.T) {
	for _, tc := range []struct {
		name            string
		workerStarted   bool
		workerUnknown   bool
		permitAttempted bool
		controlAlive    bool
		workerAlive     bool
		wantProof       bool
	}{
		{name: "worker never started", wantProof: true},
		{name: "rejected lease with both groups gone", workerStarted: true, wantProof: true},
		{name: "started worker without identity", workerStarted: true, workerUnknown: true},
		{name: "permit attempted with both groups gone", workerStarted: true, permitAttempted: true},
		{name: "control group still alive", controlAlive: true},
		{name: "worker group still alive", workerStarted: true, workerAlive: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, control, _, stopControl := darwinLaunchStoppedFixtureGroup(t)
			req := domain.RunRequest{
				WorktreeVolume: &domain.WorktreeVolumeExecution{Generation: strings.Repeat("a", 32)},
				NativeScope:    &domain.NativeExecutionScope{NodeID: "fixture"},
			}
			run := &darwinCodexRun{request: req, profile: t.TempDir(), permitAttempted: tc.permitAttempted}
			run.bindControl(control)
			if !tc.controlAlive {
				stopControl()
			}
			var worker domain.ProcessIdentity
			if tc.workerStarted {
				cmd, identity, done, stopWorker := darwinLaunchStoppedFixtureGroup(t)
				run.worker, worker = cmd, identity
				if !tc.workerUnknown {
					run.workerID = worker
				}
				if !tc.workerAlive {
					stopWorker()
					run.workerDone = done
				}
			}
			if proof := run.volumeLaunchStopped(context.Background()); proof != nil {
				t.Fatalf("proof before close: %+v", proof)
			}
			if _, err := run.close(); err != nil {
				t.Fatal(err)
			}
			proof := run.volumeLaunchStopped(context.Background())
			if !tc.wantProof {
				if proof != nil {
					t.Fatalf("unexpected proof: %+v", proof)
				}
				return
			}
			if proof == nil || proof.Generation != req.WorktreeVolume.Generation ||
				proof.ScopeHash != req.NativeScope.Fingerprint() || proof.Control != control {
				t.Fatalf("invalid proof: %+v", proof)
			}
			if tc.workerStarted && (proof.Worker == nil || *proof.Worker != worker) || !tc.workerStarted && proof.Worker != nil {
				t.Fatalf("incorrect worker identity: %+v", proof.Worker)
			}
		})
	}
}

func darwinLaunchStoppedFixtureGroup(t *testing.T) (*exec.Cmd, domain.ProcessIdentity, chan struct{}, func()) {
	t.Helper()
	cmd := exec.Command("/bin/cat")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		_ = input.Close()
		t.Fatal(err)
	}
	done := make(chan struct{})
	var once sync.Once
	stop := func() {
		once.Do(func() {
			_ = input.Close()
			if err := cmd.Wait(); err != nil {
				t.Error(err)
			}
			close(done)
		})
	}
	t.Cleanup(stop)
	identity, err := identify(cmd.Process.Pid)
	if err != nil || identity.PID <= 1 || identity.PID != identity.PGID {
		t.Fatalf("identify child group: %+v, %v", identity, err)
	}
	return cmd, identity, done, stop
}
