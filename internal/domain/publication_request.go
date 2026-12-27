package domain

import "time"

type PublicationRequestState string

const (
	PublicationWaiting PublicationRequestState = "waiting"
	PublicationReady   PublicationRequestState = "ready"
	PublicationSettled PublicationRequestState = "settled"
)

type PublicationTarget struct {
	Position      int
	RepositoryID  ID
	Name          string
	Revision      int64
	NodeID        ExecutionNodeID
	RootKey       string
	RepositoryKey string
	Repository    string
	Branch        string
	TreeID        ID
	Seal          WorktreeSeal
	Head          string
	Result        string
	Succeeded     bool
	Revoked       bool
}

type PublicationSource string

const (
	PublicationInitial   PublicationSource = "task"
	PublicationFollowup  PublicationSource = "input"
	PublicationCompleted PublicationSource = "completed"
)

type PublicationAuthority struct {
	Scope
	SourceMessageID   ID
	Source            PublicationSource
	SourceHash        string
	InputTurnID       ID
	TaskID            ID
	TaskRevision      int64
	MandateID         ID
	Generation        int64
	AssignmentID      ID
	AttemptID         ID
	TurnID            ID
	Action            PublicationAction
	Selected          bool
	NamedRepositoryID ID
	State             PublicationRequestState
	ExpiresAt         time.Time
}

type PublicationRequest struct {
	PublicationAuthority
	Targets []PublicationTarget
	Result  string
	Version int64
}
