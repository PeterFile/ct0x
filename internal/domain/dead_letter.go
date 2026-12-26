package domain

import "time"

type DeadLetterStage string
type DeadLetterState string
type DeadLetterAction string

const (
	DeadLetterRoute    DeadLetterStage = "route"
	DeadLetterDelivery DeadLetterStage = "delivery"
	DeadLetterRecovery DeadLetterStage = "recovery"

	DeadLetterOpen     DeadLetterState = "open"
	DeadLetterReplayed DeadLetterState = "replayed"
	DeadLetterArchived DeadLetterState = "archived"

	DeadLetterReplay  DeadLetterAction = "replay"
	DeadLetterArchive DeadLetterAction = "archive"
)

type DeadLetterQuery struct {
	PageQuery
	State             DeadLetterState
	Stage             DeadLetterStage
	RecipientMemberID ID
	MessageID         ID
	Text              string
}

type DeadLetter struct {
	ID                 ID                `json:"id"`
	Message            Message           `json:"message"`
	Stage              DeadLetterStage   `json:"stage"`
	State              DeadLetterState   `json:"state"`
	Reason             string            `json:"reason"`
	FailedAt           time.Time         `json:"failed_at"`
	RecipientMemberIDs []ID              `json:"recipient_member_ids"`
	DeliveryID         ID                `json:"delivery_id,omitempty"`
	TurnID             ID                `json:"turn_id,omitempty"`
	CanReplay          bool              `json:"can_replay"`
	CanReassign        bool              `json:"can_reassign"`
	Advice             string            `json:"advice,omitempty"`
	History            []DeadLetterEvent `json:"history"`
}

type DeadLetterEvent struct {
	At                 time.Time `json:"at"`
	Detail             string    `json:"detail"`
	RecipientMemberIDs []ID      `json:"recipient_member_ids,omitempty"`
	TurnID             ID        `json:"turn_id,omitempty"`
}

type DeadLetterRecord struct {
	DeadLetter
	WakeupID  ID
	TargetIDs []ID
}

type DeadLetterInput struct {
	Action DeadLetterAction `json:"action"`
	Items  []DeadLetterItem `json:"items"`
}

type DeadLetterItem struct {
	ID                 ID   `json:"id"`
	RecipientMemberIDs []ID `json:"recipient_member_ids,omitempty"`
}

type DeadLetterResult struct {
	Items []DeadLetterReceipt `json:"items"`
}

const (
	DeadLetterUnchanged = "unchanged"
	DeadLetterSkipped   = "skipped"
)

type DeadLetterReceipt struct {
	ID     ID              `json:"id"`
	Status DeadLetterState `json:"status"`
	Detail string          `json:"detail"`
}
