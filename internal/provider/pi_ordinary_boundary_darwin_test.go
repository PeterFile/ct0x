package provider

import (
	"os/exec"
	"testing"
)

func ordinaryPiVisibleFixture(t *testing.T, cmd *exec.Cmd, _, _ string) *exec.Cmd {
	t.Helper()
	if cmd.Path != darwinSandbox {
		t.Fatalf("ordinary Pi launcher is %s", cmd.Path)
	}
	return cmd
}
