package domain

import "time"

type TraceStats struct {
	Usage               UsageTotals `json:"usage"`
	IncompleteUsageRuns int         `json:"incomplete_usage_runs"`
	ToolCalls           int         `json:"tool_calls"`
	FailedTools         int         `json:"failed_tools"`
	IncompleteToolRuns  int         `json:"incomplete_tool_runs"`
	FailedRuns          int         `json:"failed_runs"`
	ElapsedMS           *int64      `json:"elapsed_ms,omitempty"`
}

type RunTrace struct {
	Scope
	RunID   ID          `json:"run_id"`
	TaskID  ID          `json:"task_id,omitempty"`
	Runs    []TraceRun  `json:"runs"`
	Links   []TraceLink `json:"links"`
	Stats   TraceStats  `json:"stats"`
	Partial bool        `json:"partial,omitempty"`
}

type TraceRun struct {
	ID                ID          `json:"id"`
	TaskID            ID          `json:"task_id,omitempty"`
	MemberID          ID          `json:"member_id"`
	MemberName        string      `json:"member_name"`
	State             RunState    `json:"state"`
	MessageID         ID          `json:"message_id"`
	RootMessageID     ID          `json:"root_message_id,omitempty"`
	ReplyMessageID    ID          `json:"reply_message_id,omitempty"`
	CreatedAt         time.Time   `json:"created_at"`
	AcceptedAt        *time.Time  `json:"accepted_at,omitempty"`
	FinishedAt        *time.Time  `json:"finished_at,omitempty"`
	Stats             TraceStats  `json:"stats"`
	Model             string      `json:"model,omitempty"`
	UsageCalls        []UsageCall `json:"usage_calls,omitempty"`
	UsageCallsCropped bool        `json:"usage_calls_cropped,omitempty"`
}

type TraceLinkKind string

const (
	TraceDelegation TraceLinkKind = "delegation"
	TraceReport     TraceLinkKind = "report"
	TraceQuestion   TraceLinkKind = "question"
	TraceRetry      TraceLinkKind = "retry"
	TraceDiscussion TraceLinkKind = "discussion"
	TraceResume     TraceLinkKind = "resume"
)

type TraceLink struct {
	Kind       TraceLinkKind `json:"kind"`
	FromRunID  ID            `json:"from_run_id"`
	ToRunID    ID            `json:"to_run_id,omitempty"`
	MemberID   ID            `json:"member_id,omitempty"`
	SourceID   ID            `json:"source_id"`
	State      string        `json:"state"`
	CreatedAt  time.Time     `json:"created_at"`
	FinishedAt *time.Time    `json:"finished_at,omitempty"`
}
