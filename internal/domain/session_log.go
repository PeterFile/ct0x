package domain

import "time"

type SessionLogQuery struct {
	PageQuery
	Scope
	MemberID, SessionID, AnchorRunID ID
}

type SessionLog struct {
	Scope
	ID                  ID          `json:"id"`
	FirstRunID          ID          `json:"first_run_id"`
	SessionID           ID          `json:"session_id"`
	Native              bool        `json:"native"`
	MemberID            ID          `json:"member_id"`
	MemberName          string      `json:"member_name"`
	ProjectName         string      `json:"project_name"`
	ChannelName         string      `json:"channel_name"`
	TaskID              ID          `json:"task_id,omitempty"`
	TaskTitle           string      `json:"task_title,omitempty"`
	ProviderID          string      `json:"provider_id"`
	Model               string      `json:"model,omitempty"`
	Preview             string      `json:"preview,omitempty"`
	MessageID           ID          `json:"message_id,omitempty"`
	ReplyMessageID      ID          `json:"reply_message_id,omitempty"`
	StartedAt           time.Time   `json:"started_at"`
	CreatedAt           time.Time   `json:"created_at"`
	State               RunState    `json:"state"`
	Rounds              int         `json:"rounds"`
	FailedRounds        int         `json:"failed_rounds"`
	FailedTools         bool        `json:"failed_tools,omitempty"`
	IncompleteUsageRuns int         `json:"incomplete_usage_runs,omitempty"`
	Usage               UsageTotals `json:"usage"`
}
