package domain

type ToolCoordinateTaskInput struct {
	ToolWrite
	TaskID          ID     `json:"task_id"`
	Action          string `json:"action"`
	SourceMessageID ID     `json:"source_message_id,omitempty"`
	Correction      string `json:"correction,omitempty"`
}

type ToolConfirmWorkInputArgs struct {
	ToolWrite
	WorkInputID ID `json:"work_input_id"`
}

type ToolReadTaskProgressInput struct {
	ReportID ID `json:"report_id,omitempty"`
	TaskID   ID `json:"task_id"`
}

type TaskArtifactFile struct {
	SHA256    string `json:"sha256,omitempty"`
	Path      string `json:"path"`
	SizeBytes int64  `json:"size_bytes"`
}

type TaskArtifactSpace struct {
	ReadDir  string             `json:"read_dir"`
	WriteDir string             `json:"write_dir,omitempty"`
	Files    []TaskArtifactFile `json:"files,omitempty"`
}

type ToolReadTaskProgressResult struct {
	Outcome             TaskStatus         `json:"outcome,omitempty"`
	ReportID            ID                 `json:"report_id,omitempty"`
	ReportMemberID      ID                 `json:"report_member_id,omitempty"`
	ReportTurnID        ID                 `json:"report_turn_id,omitempty"`
	ReportDelegationID  ID                 `json:"report_delegation_id,omitempty"`
	TaskID              ID                 `json:"task_id"`
	Title               string             `json:"title"`
	Status              TaskStatus         `json:"status"`
	AssigneeMemberID    ID                 `json:"assignee_member_id,omitempty"`
	LatestReport        string             `json:"latest_report,omitempty"`
	AttemptState        RunState           `json:"attempt_state,omitempty"`
	AttemptReason       string             `json:"attempt_reason,omitempty"`
	NeedsReconciliation bool               `json:"needs_reconciliation,omitempty"`
	Delegations         []WorkDelegation   `json:"delegations,omitempty"`
	ArtifactReadDir     string             `json:"artifact_read_dir,omitempty"`
	Artifacts           []TaskArtifactFile `json:"artifacts,omitempty"`
}
