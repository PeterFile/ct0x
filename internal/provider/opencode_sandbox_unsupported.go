//go:build !linux || !amd64

package provider

import "os"

func openCodeSandboxAvailable() bool         { return false }
func openCodeExecutableFormat(*os.File) bool { return false }
