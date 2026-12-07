package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

type NativeExecutionScope struct {
	NodeID         ExecutionNodeID
	WorkingDir     string
	Roots          []NativeExecutionRoot
	GitControlFile string             `json:"GitControlFile,omitempty"`
	WorktreeGit    *NativeWorktreeGit `json:"WorktreeGit,omitempty"`
}

type NativeWorktreeGit struct {
	SourceRoot string
	BaseCommit string
}

func (scope NativeExecutionScope) Fingerprint() string {
	data, _ := json.Marshal(scope)
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

type NativeExecutionRoot struct {
	GrantID     ID
	ResourceKey string
	Path        string
	Writable    bool
}

type NativeWorkerIdentity struct {
	PID              int    `json:"pid"`
	PGID             int    `json:"pgid,omitempty"`
	StartedAt        string `json:"started_at"`
	BootID           string `json:"boot_id"`
	PIDNamespace     string `json:"pid_namespace"`
	NetworkNamespace string `json:"network_namespace"`
	LandlockABI      int    `json:"landlock_abi"`
	Sandbox          string `json:"sandbox,omitempty"`
}

func (w NativeWorkerIdentity) Valid() bool {
	if w.PID <= 1 || w.BootID == "" || w.StartedAt == "" {
		return false
	}
	switch w.Sandbox {
	case "":
		return w.PGID == 0 && w.PIDNamespace != "" && w.NetworkNamespace != "" && w.LandlockABI >= 4
	case "darwin-seatbelt":
		return w.PGID == w.PID && w.PIDNamespace == "" && w.NetworkNamespace == "" && w.LandlockABI == 0
	default:
		return false
	}
}

type NativeWorkerLease struct {
	Worker    NativeWorkerIdentity `json:"worker"`
	ScopeHash string               `json:"scope_hash"`
}

type NativeWorkerReceipt struct {
	Lease   NativeWorkerLease `json:"lease"`
	Drained bool              `json:"drained"`
}

type NativeInventoryReference struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

type NativeWorkerRecord struct {
	Lease    NativeWorkerLease        `json:"lease"`
	Scope    NativeExecutionScope     `json:"scope"`
	Baseline NativeInventoryReference `json:"baseline"`
}
