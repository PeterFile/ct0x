//go:build !darwin && (!linux || (!amd64 && !arm64))

package provider

import (
	"os"
	"os/exec"

	"agentworkspace/internal/domain"
)

func offlineSandboxAvailable() bool         { return false }
func offlineExecutableFormat(*os.File) bool { return false }

func offlineSandboxCommand(string, string, string) (*exec.Cmd, error) {
	return nil, domain.Unavailable
}
