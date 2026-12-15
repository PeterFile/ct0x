package platform_test

import (
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func awaitWorkspaceMCPWriteState(t *testing.T, f fixture, turn domain.ID, state domain.RunState) {
	t.Helper()
	var run domain.AgentRun
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); {
		var err error
		run, err = f.s.AgentRun(f.ctx, turn)
		if err != nil {
			t.Fatal(err)
		}
		if run.State == state {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("write turn %s state = %s, want %s", turn, run.State, state)
}
