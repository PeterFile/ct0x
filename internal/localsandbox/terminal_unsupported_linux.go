//go:build linux && !amd64 && !arm64

package localsandbox

func runTerminalHelper(int, int, launchPlan, Receipt) error { return ErrUnavailable }
