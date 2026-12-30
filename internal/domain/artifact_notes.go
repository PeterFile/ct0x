package domain

import "time"

type ArtifactAnchor struct {
	Kind        string   `json:"kind"`
	Label       string   `json:"label"`
	Quote       string   `json:"quote,omitempty"`
	Before      string   `json:"before,omitempty"`
	After       string   `json:"after,omitempty"`
	Start       *float64 `json:"start,omitempty"`
	End         *float64 `json:"end,omitempty"`
	Line        int      `json:"line,omitempty"`
	EndLine     int      `json:"endLine,omitempty"`
	Page        int      `json:"page,omitempty"`
	X           *float64 `json:"x,omitempty"`
	Y           *float64 `json:"y,omitempty"`
	Width       *float64 `json:"width,omitempty"`
	Height      *float64 `json:"height,omitempty"`
	Target      string   `json:"target,omitempty"`
	Sheet       string   `json:"sheet,omitempty"`
	Row         int      `json:"row,omitempty"`
	Col         int      `json:"col,omitempty"`
	EndRow      int      `json:"endRow,omitempty"`
	EndCol      int      `json:"endCol,omitempty"`
	Cell        string   `json:"cell,omitempty"`
	Fingerprint string   `json:"fingerprint,omitempty"`
}

type ArtifactNoteState string

const (
	ArtifactNoteDraft     ArtifactNoteState = "draft"
	ArtifactNoteSubmitted ArtifactNoteState = "submitted"
	ArtifactNoteReported  ArtifactNoteState = "reported"
	ArtifactNoteResolved  ArtifactNoteState = "resolved"
	ArtifactNoteIgnored   ArtifactNoteState = "ignored"
)

type ArtifactNoteEvent struct {
	Reason string            `json:"reason,omitempty"`
	State  ArtifactNoteState `json:"state"`
	At     time.Time         `json:"at"`
	Body   string            `json:"body,omitempty"`
	Report string            `json:"report,omitempty"`
}

type ArtifactNoteRef struct {
	ID       ID  `json:"id"`
	Revision int `json:"revision"`
}

type ArtifactNote struct {
	Part  int `json:"part,omitempty"`
	Parts int `json:"parts,omitempty"`
	ArtifactNoteRef
	ArtifactID       ID                  `json:"artifact_id"`
	VersionID        ID                  `json:"version_id"`
	Anchor           ArtifactAnchor      `json:"anchor"`
	Body             string              `json:"body"`
	State            ArtifactNoteState   `json:"state"`
	CreatedAt        time.Time           `json:"created_at"`
	UpdatedAt        time.Time           `json:"updated_at"`
	Version          ArtifactVersion     `json:"version"`
	ParentID         ID                  `json:"parent_id,omitempty"`
	BatchID          ID                  `json:"batch_id,omitempty"`
	Instruction      string              `json:"instruction,omitempty"`
	Progress         string              `json:"progress,omitempty"`
	Reason           string              `json:"reason,omitempty"`
	CurrentVersionID ID                  `json:"current_version_id,omitempty"`
	ResultDeleted    bool                `json:"result_deleted,omitempty"`
	ResultVersionID  ID                  `json:"result_version_id,omitempty"`
	ResultRunID      ID                  `json:"result_run_id,omitempty"`
	Report           string              `json:"report,omitempty"`
	History          []ArtifactNoteEvent `json:"history,omitempty"`
	MessageID        ID                  `json:"-"`
}

type ArtifactNoteAction struct {
	Action      string            `json:"action"`
	VersionID   ID                `json:"version_id,omitempty"`
	ParentID    ID                `json:"parent_id,omitempty"`
	Anchor      *ArtifactAnchor   `json:"anchor,omitempty"`
	Body        string            `json:"body,omitempty"`
	Instruction string            `json:"instruction,omitempty"`
	Items       []ArtifactNoteRef `json:"items,omitempty"`
}

type ArtifactNoteResult struct {
	Items   []ArtifactNote `json:"items"`
	BatchID ID             `json:"batch_id,omitempty"`
}

type ArtifactFeedbackGroup struct {
	Part  int
	Parts int
	Scope
	MessageID   ID
	BatchID     ID
	MemberID    ID
	TaskID      ID
	Instruction string
}

type ArtifactNoteQuery struct {
	PageQuery
	ArtifactID ID
	IDs        []ID
	TurnID     ID
}

type ArtifactFeedbackProgress struct {
	WakeupID  ID
	NeedsWork bool
	Delivery  DeliveryState
	Wakeup    WakeupState
	Failure   string
	RunID     ID
	RunState  RunState
	Accepted  bool
}
