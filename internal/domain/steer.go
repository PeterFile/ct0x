package domain

import "context"

type SteerOutcome string

const (
	SteerAccepted SteerOutcome = "accepted"
	SteerRejected SteerOutcome = "rejected"
	SteerUnknown  SteerOutcome = "unknown"
)

type SteerTarget struct {
	NativeSessionID string            `json:"native_session_id"`
	NativeTurnID    string            `json:"native_turn_id"`
	Selection       ProviderSelection `json:"selection"`
}

type SteerRequest struct {
	SessionID  ID
	MessageID  ID
	ClaimToken string
	Target     SteerTarget
	Text       string
}

type SteerReceipt struct {
	Outcome      SteerOutcome `json:"outcome"`
	NativeTurnID string       `json:"native_turn_id,omitempty"`
}

type SteerProvider interface {
	ActiveSteerTarget(sessionID ID, claimToken string) (SteerTarget, bool)
	Steer(context.Context, SteerRequest) SteerReceipt
}

type SteerReconciler interface {
	ReconcileSteer(context.Context, SteerRequest) SteerReceipt
}
