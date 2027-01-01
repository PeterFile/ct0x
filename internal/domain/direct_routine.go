package domain

import "time"

type DirectRoutineInput struct {
	Timezone   string `json:"timezone"`
	Action     string `json:"action,omitempty"`
	ScheduleID ID     `json:"schedule_id,omitempty"`
	Version    int64  `json:"version,omitempty"`
}

type DirectRoutine struct {
	ChatID    ID        `json:"chat_id"`
	MessageID ID        `json:"message_id"`
	SourceID  ID        `json:"source_id"`
	ReviewID  ID        `json:"review_id"`
	State     string    `json:"state"`
	Suggested bool      `json:"suggested,omitempty"`
	Timezone  string    `json:"timezone"`
	NextAt    time.Time `json:"next_at"`
	ExpiresAt time.Time `json:"expires_at"`
	ScheduleInput
	Previous     *Schedule `json:"previous,omitempty"`
	Saved        *Schedule `json:"saved,omitempty"`
	NoticeID     ID        `json:"notice_id,omitempty"`
	SourceTurnID ID        `json:"-"`
	BotVersion   time.Time `json:"-"`
}

type DirectRoutineDecision struct {
	Action   string `json:"action"`
	ReviewID ID     `json:"review_id"`
}
