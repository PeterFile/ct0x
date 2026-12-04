package provider

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestNativeCodexProtocolRequiresWorkerForTurn(t *testing.T) {
	for _, tc := range []struct {
		name           string
		mode           string
		deadAt         int
		want           domain.RunState
		dispatched     bool
		readonlyResume bool
	}{
		{"running worker", "native-positive", 0, domain.RunSucceeded, true, false},
		{"resumed read-only worker", "native-positive", 0, domain.RunSucceeded, true, true},
		{"local environment refused", "native-wrong-environment", 0, domain.RunNotStarted, false, false},
		{"worker lost before dispatch", "native-positive", 3, domain.RunUnknown, false, false},
		{"worker lost before completion", "native-positive", 4, domain.RunUnknown, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cwd := t.TempDir()
			cmd := exec.Command(fixture(t, "codex", tc.mode), "app-server")
			cmd.Dir = cwd
			w, err := startWire(ctx, cmd, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer w.close()
			checks := 0
			protocol := codexProtocol{w: w, requireWorker: func() error {
				checks++
				if checks == tc.deadAt {
					return domain.Unavailable
				}
				return nil
			}}
			receipt := domain.ExecutionReceipt{State: domain.RunNotStarted}
			req := domain.RunRequest{CWD: cwd, Prompt: "only new input", NativeScope: &domain.NativeExecutionScope{WorkingDir: cwd,
				Roots: []domain.NativeExecutionRoot{{Path: cwd, Writable: true}}}}
			if tc.readonlyResume {
				req.NativeSessionID = "native-1"
				req.NativeScope.Roots[0].Writable = false
			}
			err = runCodex(&protocol, req, &receipt, nil, false, false)
			if receipt.State != tc.want || (err == nil) != (tc.want == domain.RunSucceeded) {
				t.Fatalf("state=%s, error=%v, liveness checks=%d", receipt.State, err, checks)
			}
			trace, err := os.ReadFile(filepath.Join(cwd, "turn-observed"))
			if tc.dispatched && (err != nil || string(trace) != "remote-worker") ||
				!tc.dispatched && !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("turn dispatch observed=%q, error=%v", trace, err)
			}
		})
	}
}
