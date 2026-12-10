package provider

import (
	"encoding/json"
	"os/exec"
	"slices"
	"testing"

	"golang.org/x/sys/unix"
)

func ordinaryPiVisibleFixture(t *testing.T, cmd *exec.Cmd, work, visible string) *exec.Cmd {
	t.Helper()
	i := slices.Index(cmd.Args, nativeControlRunnerArg)
	if i < 0 || i+2 >= len(cmd.Args) {
		t.Fatal("ordinary Pi did not use the native Linux launcher")
	}
	var plan nativeControlPlan
	if err := json.Unmarshal([]byte(cmd.Args[i+1]), &plan); err != nil || !plan.PiOrdinary || !plan.ModelOnly {
		t.Fatalf("ordinary Pi plan is invalid: %v", err)
	}
	if err := plan.add(visible, visible, unix.S_IFREG, 0, false); err != nil {
		t.Fatal(err)
	}
	probe, err := nativeControlCommand(cmd.Args[i+2], cmd.Args[i+3:], work, plan)
	if err != nil {
		t.Fatal(err)
	}
	return probe
}
