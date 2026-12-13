package domain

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
	SubmissionID ID                  `json:"submission_id"`
	Revision     string              `json:"revision"`
	Pack         VerificationTreeRef `json:"pack"`
}

const (
	NativeVerificationTreeEvent       = "native_verification_tree"
	NativeVerificationSubmissionEvent = "native_verification_submission"
)
