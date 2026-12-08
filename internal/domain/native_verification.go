package domain

import "context"

type VerificationTreeRef struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Tree   string `json:"tree"`
}

const VerificationSnapshotDirectory = "directory"

type NativeVerificationTree struct {
	Scope
	TaskID       ID                       `json:"task_id"`
	TaskRevision int64                    `json:"task_revision"`
	AttemptID    ID                       `json:"attempt_id"`
	AuthorTurnID ID                       `json:"author_turn_id"`
	SnapshotKind string                   `json:"snapshot_kind,omitempty"`
	Seal         WorktreeSeal             `json:"seal"`
	Pack         VerificationTreeRef      `json:"pack"`
	AuthorVolume DarwinVerificationAuthor `json:"author_volume,omitzero"`
}

type DarwinVerificationAuthor struct {
	Generation   string `json:"generation"`
	VolumeUUID   string `json:"volume_uuid"`
	RootIdentity string `json:"root_identity"`
	Fence        string `json:"fence"`
	Snapshot     string `json:"snapshot"`
}

type NativeVerificationTarget struct {
	RequestID    ID                  `json:"request_id"`
	SubmissionID ID                  `json:"submission_id"`
	Revision     string              `json:"revision"`
	Pack         VerificationTreeRef `json:"pack"`
}

type NativeVerificationCommand struct {
	ItemID        string `json:"item_id"`
	CommandSHA256 string `json:"command_sha256"`
	ExitCode      int    `json:"exit_code"`
}

type DarwinVerificationProvider interface {
	SupportsDarwinVerification(providerID string) bool
	InspectDarwinVerification(context.Context, DarwinVerificationLease) (ProcessState, error)
	CleanupDarwinVerification(context.Context, DarwinVerificationLease) error
}

type DarwinVerificationLease struct {
	Target     NativeVerificationTarget `json:"target"`
	ScopeHash  string                   `json:"scope_hash"`
	Control    ProcessIdentity          `json:"control"`
	Worker     ProcessIdentity          `json:"worker"`
	ScratchDir string                   `json:"scratch_dir"`
	ScratchKey string                   `json:"scratch_key"`
}

type DarwinVerificationReceipt struct {
	Lease DarwinVerificationLease `json:"lease"`
}

type DarwinVerificationAuthority struct {
	TaskID              ID    `json:"task_id"`
	TaskRevision        int64 `json:"task_revision"`
	MandateID           ID    `json:"mandate_id"`
	AuthorityGeneration int64 `json:"authority_generation"`
	PolicyID            ID    `json:"policy_id"`
	PolicyRevision      int64 `json:"policy_revision"`
	MemberID            ID    `json:"member_id"`
	SessionID           ID    `json:"session_id"`
	Generation          int64 `json:"generation"`
}

type DarwinVerificationRecord struct {
	Target    NativeVerificationTarget    `json:"target"`
	Scope     NativeExecutionScope        `json:"scope"`
	Authority DarwinVerificationAuthority `json:"authority"`
	Lease     *DarwinVerificationLease    `json:"lease,omitempty"`
}

const (
	NativeVerificationTreeEvent       = "native_verification_tree"
	NativeVerificationTargetEvent     = "native_verification_target"
	NativeVerificationSubmissionEvent = "native_verification_submission"
	NativeVerificationCommandEvent    = "native_verification_command"
	DarwinVerificationRecordEvent     = "darwin_verification_record"
)
