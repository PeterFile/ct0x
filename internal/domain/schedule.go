package domain

import (
	"context"
	"time"
)

type ScheduleRule struct {
	Kind            string     `json:"kind"`
	At              *time.Time `json:"at,omitempty"`
	IntervalMinutes int        `json:"interval_minutes,omitempty"`
	Timezone        string     `json:"timezone,omitempty"`
	Time            string     `json:"time,omitempty"`
	Weekdays        []int      `json:"weekdays,omitempty"`
	Day             int        `json:"day,omitempty"`
}

type ScheduleTarget struct {
	Kind                  string `json:"kind"`
	GrantID               ID     `json:"grant_id,omitempty"`
	BotID                 ID     `json:"bot_id"`
	ProjectID             ID     `json:"project_id,omitempty"`
	DirectChatID          ID     `json:"direct_chat_id,omitempty"`
	ChannelID             ID     `json:"channel_id,omitempty"`
	MemberID              ID     `json:"member_id,omitempty"`
	TaskID                ID     `json:"task_id,omitempty"`
	AssignmentID          ID     `json:"assignment_id,omitempty"`
	Content               string `json:"content,omitempty"`
	AllowDuplicateRemoval bool   `json:"allow_duplicate_removal,omitempty"`
}

type ScheduleInput struct {
	Title  string         `json:"title"`
	Rule   ScheduleRule   `json:"rule"`
	Target ScheduleTarget `json:"target"`
}

type ScheduleEdit struct {
	Version               int64        `json:"version"`
	Title                 string       `json:"title"`
	Content               string       `json:"content,omitempty"`
	Rule                  ScheduleRule `json:"rule"`
	AllowDuplicateRemoval bool         `json:"allow_duplicate_removal,omitempty"`
}

type ScheduleState string

const (
	ScheduleActive     ScheduleState = "active"
	SchedulePaused     ScheduleState = "paused"
	ScheduleAutoPaused ScheduleState = "auto_paused"
	ScheduleCompleted  ScheduleState = "completed"
	ScheduleDisabled   ScheduleState = "disabled"
)

type Schedule struct {
	LastSlot *time.Time `json:"-"`
	ScheduleInput
	ID                  ID               `json:"id"`
	ExecutorBotID       ID               `json:"executor_bot_id,omitempty"`
	Version             int64            `json:"version"`
	State               ScheduleState    `json:"state"`
	NextAt              *time.Time       `json:"next_at,omitempty"`
	ConsecutiveFailures int              `json:"consecutive_failures"`
	CreatedAt           time.Time        `json:"created_at"`
	UpdatedAt           time.Time        `json:"updated_at"`
	ActiveRunID         ID               `json:"active_run_id,omitempty"`
	LastRunState        ScheduleRunState `json:"last_run_state,omitempty"`
}

type SchedulePreviewInput struct {
	ScheduleRule
	ScheduleID ID    `json:"schedule_id,omitempty"`
	Version    int64 `json:"version,omitempty"`
}

type SchedulePreview struct {
	Times []time.Time `json:"times"`
}

type ScheduleAction struct {
	Action  string `json:"action"`
	Version int64  `json:"version"`
}

type ScheduleRunState string

const (
	ScheduleRunning   ScheduleRunState = "running"
	ScheduleUnknown   ScheduleRunState = "unknown"
	ScheduleSucceeded ScheduleRunState = "succeeded"
	ScheduleFailed    ScheduleRunState = "failed"
	ScheduleSkipped   ScheduleRunState = "skipped"
)

type ScheduleRun struct {
	ID            ID                     `json:"id"`
	ScheduleID    ID                     `json:"schedule_id"`
	Version       int64                  `json:"version"`
	Trigger       string                 `json:"trigger"`
	State         ScheduleRunState       `json:"state"`
	ScheduledAt   time.Time              `json:"scheduled_at"`
	StartedAt     time.Time              `json:"started_at"`
	FinishedAt    *time.Time             `json:"finished_at,omitempty"`
	Missed        int64                  `json:"missed"`
	Reason        string                 `json:"reason,omitempty"`
	InspectionID  ID                     `json:"inspection_id,omitempty"`
	DirectChatID  ID                     `json:"direct_chat_id,omitempty"`
	MessageID     ID                     `json:"message_id,omitempty"`
	TurnID        ID                     `json:"turn_id,omitempty"`
	ChannelResult *ScheduleChannelResult `json:"channel_result,omitempty"`
	RemovedCount  int                    `json:"removed_count"`
	DeadLetter    bool                   `json:"-"`
	ArchivedAt    *time.Time             `json:"-"`
}

type ScheduleRunPage struct {
	Page[ScheduleRun]
	ActiveRun *ScheduleRun `json:"active_run,omitempty"`
}

type ScheduleChannelResult struct {
	Scope
	MemberID       ID `json:"member_id"`
	MessageID      ID `json:"message_id"`
	DeliveryID     ID `json:"delivery_id"`
	TaskID         ID `json:"task_id,omitempty"`
	TurnID         ID `json:"turn_id,omitempty"`
	ReplyMessageID ID `json:"reply_message_id,omitempty"`
}

type ScheduledDelivery struct {
	Scope
	RunID          ID
	RunState       ScheduleRunState
	DeliveryID     ID
	DeliveryState  DeliveryState
	WakeupState    WakeupState
	BoundTurnID    ID
	ConsumedTurnID ID
}

type ScheduleFailure struct {
	Run        ScheduleRun `json:"run"`
	Schedule   Schedule    `json:"schedule"`
	ArchivedAt *time.Time  `json:"archived_at,omitempty"`
}

type ScheduleService interface {
	PreviewSchedule(context.Context, SchedulePreviewInput) (SchedulePreview, error)
	CreateSchedule(context.Context, ScheduleInput, Mutation) (Schedule, error)
	EditSchedule(context.Context, ID, ScheduleEdit, Mutation) (Schedule, error)
	BotSchedules(context.Context, ID, PageQuery) (Page[Schedule], error)
	Schedules(context.Context, PageQuery) (Page[Schedule], error)
	Schedule(context.Context, ID) (Schedule, error)
	ChangeSchedule(context.Context, ID, ScheduleAction, Mutation) (Schedule, error)
	RunSchedule(context.Context, ID, int64, Mutation) (ScheduleRun, error)
	ScheduleRuns(context.Context, ID, PageQuery) (ScheduleRunPage, error)
	ScheduleFailures(context.Context, string, PageQuery) (Page[ScheduleFailure], error)
	ArchiveScheduleFailure(context.Context, ID, Mutation) (ScheduleFailure, error)
}

type ScheduleReader interface {
	Schedules(PageQuery) (Page[Schedule], error)
	BotSchedules(ID, PageQuery) (Page[Schedule], error)
	BotScheduleCount(ID) (int, error)
	Schedule(ID) (Schedule, error)
	ScheduleRuns(Schedule, PageQuery) (Page[ScheduleRun], error)
	ScheduleRun(ID) (ScheduleRun, error)
	ScheduledDirectTurn(ID) (ScheduleRun, error)
	RunningScheduledInspections() ([]ScheduleRun, error)
	ScheduleFailures(bool, PageQuery) (Page[ScheduleRun], error)
	NextSchedule() (ID, time.Time, error)
	PendingScheduleRuns() ([]ScheduleRun, error)
	ScheduledDeliveries(ID) ([]ScheduledDelivery, error)
}

type ScheduleTransaction interface {
	InsertSchedule(Schedule) error
	EditSchedule(Schedule) error
	UpdateSchedule(Schedule) error
	InsertScheduleRun(ScheduleRun, string) error
	CoalesceScheduledInspection(ScheduleRun, string) error
	UpdateScheduleRun(ScheduleRun) error
	BindScheduledDelivery(ID, ScheduleChannelResult) error
}
