//go:build !darwin && (!linux || (!amd64 && !arm64))

package provider

import (
	"context"
	"os"
	"os/exec"

	"agentworkspace/internal/domain"
)

func offlineSandboxAvailable() bool         { return false }
func offlineExecutableFormat(*os.File) bool { return false }
func policyExecutableFormat(*os.File) bool  { return false }

func offlineSandboxCommand(string, string, string) (*exec.Cmd, error) {
	return nil, domain.Unavailable
}

func policySandboxCommand(string, string, string, string, []string, []string, []string, []string, string, uint16, string) (*exec.Cmd, error) {
	return nil, domain.Unavailable
}

type sandboxFence struct{}

func attachPolicySandboxFence(*exec.Cmd) (*sandboxFence, error)       { return nil, nil }
func (*sandboxFence) armAndPermit(context.Context, func() error) error { return nil }
func (*sandboxFence) drained() bool                                    { return true }
func (*sandboxFence) close()                                           {}
