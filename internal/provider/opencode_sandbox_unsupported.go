//go:build !linux || !amd64

package provider

import (
	"net"
	"os"

	"agentworkspace/internal/domain"
)

func openCodeSandboxAvailable() bool         { return false }
func openCodeExecutableFormat(*os.File) bool { return false }

func listenOpenCodeModelSocket(string) (*net.UnixListener, error) { return nil, domain.Unavailable }
