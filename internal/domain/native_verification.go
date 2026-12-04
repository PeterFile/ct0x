package domain

type VerificationTreeRef struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Tree   string `json:"tree"`
}

type NativeVerificationTree struct {
	Scope
	TaskID       ID                  `json:"task_id"`
	TaskRevision int64               `json:"task_revision"`
	AttemptID    ID                  `json:"attempt_id"`
	AuthorTurnID ID                  `json:"author_turn_id"`
	Seal         WorktreeSeal        `json:"seal"`
	Pack         VerificationTreeRef `json:"pack"`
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

const (
	NativeVerificationTreeEvent       = "native_verification_tree"
	NativeVerificationTargetEvent     = "native_verification_target"
	NativeVerificationSubmissionEvent = "native_verification_submission"
	NativeVerificationCommandEvent    = "native_verification_command"
)
