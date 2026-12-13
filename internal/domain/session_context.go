package domain

import "time"

type SessionContext struct {
	SessionID ID             `json:"session_id"`
	Window    *SessionWindow `json:"window,omitempty"`
	Page[CompactionRecord]
}

type SessionWindow struct {
	Model        string             `json:"model"`
	Basis        ContextWindowBasis `json:"basis"`
	WindowTokens int64              `json:"window_tokens"`
	LatestTokens *int64             `json:"latest_tokens,omitempty"`
	PeakTokens   *int64             `json:"peak_tokens,omitempty"`
	ObservedAt   time.Time          `json:"observed_at"`
}

type CompactionTrigger string

const (
	CompactionManual    CompactionTrigger = "manual"
	CompactionAutomatic CompactionTrigger = "automatic"
)

type CompactionRecord struct {
	RequestID      ID                `json:"request_id"`
	Trigger        CompactionTrigger `json:"trigger,omitempty"`
	Mode           string            `json:"mode,omitempty"`
	State          CompactionState   `json:"state"`
	RequestedAt    time.Time         `json:"requested_at"`
	NativeFailedAt *time.Time        `json:"native_failed_at,omitempty"`
	FinishedAt     *time.Time        `json:"finished_at,omitempty"`
	Unknown        bool              `json:"unknown,omitempty"`
	Before         *SessionWindow    `json:"before,omitempty"`
	FirstAfter     *SessionWindow    `json:"first_after,omitempty"`
}
