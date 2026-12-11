package domain

import "time"

type SteerState string

const (
	SteerStatePending  SteerState = "pending"
	SteerStateSending  SteerState = "sending"
	SteerStateAccepted SteerState = "accepted"
	SteerStateRejected SteerState = "rejected"
	SteerStateUnknown  SteerState = "unknown"
)

type SteerRecord struct {
	Scope
	MessageID  ID
	TurnID     ID
	SessionID  ID
	MemberID   ID
	Generation int64
	ClaimToken string
	Target     SteerTarget
	State      SteerState
	UpdatedAt  time.Time
}

type SteerReader interface {
	MessageSteer(ID) (SteerRecord, error)
	MessageSteers(SteerState, int) ([]SteerRecord, error)
	UnconfirmedSteers(time.Time, int) ([]SteerRecord, error)
}

type SteerTransaction interface {
	InsertMessageSteer(SteerRecord) error
	UpdateMessageSteer(ID, SteerState, SteerState, time.Time) error
	RecordSteerCheck(ID, time.Time) error
}
