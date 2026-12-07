package localsandbox

import "os/exec"

type PrivateLoopback struct {
	Socket       string
	Port         uint16
	EnvFile      string
	Tunnel       bool
	CAFile       string
	InheritedFDs int
}

func CommandWithPrivateLoopback(path string, args []string, spec Spec, relay PrivateLoopback) (*exec.Cmd, error) {
	return command(path, args, spec, &relay)
}

func Command(path string, args []string, spec Spec) (*exec.Cmd, error) {
	return command(path, args, spec, nil)
}
