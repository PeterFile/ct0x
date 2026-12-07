package provider

import (
	"os"

	"golang.org/x/sys/unix"
)

const piNativeWorkerArg = "agent-workspace-pi-native-worker"

func init() {
	if len(os.Args) != 2 || os.Args[1] != piNativeWorkerArg {
		return
	}
	seccomp, seccompErr := unix.PrctlRetInt(unix.PR_GET_SECCOMP, 0, 0, 0, 0)
	if !linuxWorkerInPrivateSandbox() || seccompErr != nil || seccomp != 2 {
		os.Exit(125)
	}
	if err := runPiNativeWorker(os.Stdin, os.Stdout); err != nil {
		os.Exit(125)
	}
	os.Exit(0)
}
