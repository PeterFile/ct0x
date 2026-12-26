package localsandbox

import "errors"

var ErrUnavailable = errors.New("Linux 内核沙箱不可用")

type ReadOnlyBind struct {
	Source string
	Target string
}

type Spec struct {
	WorkingDir           string
	ReadOnlyRoots        []string
	WritableRoots        []string
	ReadOnlyFiles        []string
	ReadOnlyBinds        []ReadOnlyBind
	PrivateDir           string
	ProtectedPaths       []string
	ToolchainRoots       []string
	AuxiliaryExecutables []string
	IsolateCompanion     bool
	RestrictExecutables  bool
	WorktreeMarkerMask   string
	ExpectedRootKeys     map[string]string
	Terminal             *TerminalSize
	PolicyTerminal       bool
	WorktreeGit          *WorktreeGitView
}

type WorktreeGitView struct {
	Directory string
	Marker    string
	CommonDir string
	Git       string
}

type Receipt struct {
	PID              int    `json:"pid"`
	PIDNamespace     uint64 `json:"pid_namespace"`
	NetworkNamespace uint64 `json:"network_namespace"`
	LandlockABI      int    `json:"landlock_abi"`
}
