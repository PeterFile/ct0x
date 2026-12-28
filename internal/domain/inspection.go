package domain

import (
	"context"
	"time"
)

type InspectionTarget struct {
	Scope
	MemberID   ID     `json:"member_id"`
	BotID      ID     `json:"bot_id"`
	ProviderID string `json:"provider_id"`
	Model      string `json:"model"`
}

type InspectionGrant struct {
	InspectionTarget
	ID          ID         `json:"id"`
	CreatedAt   time.Time  `json:"created_at"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
	Unavailable string     `json:"unavailable,omitempty"`
	RootKey     string     `json:"-"`
}

type InspectionState string

const (
	InspectionRunning   InspectionState = "running"
	InspectionSucceeded InspectionState = "succeeded"
	InspectionFailed    InspectionState = "failed"
)

type Inspection struct {
	InspectionTarget
	ID            ID              `json:"id"`
	GrantID       ID              `json:"grant_id"`
	State         InspectionState `json:"state"`
	StartedAt     time.Time       `json:"started_at"`
	FinishedAt    *time.Time      `json:"finished_at,omitempty"`
	Error         string          `json:"error,omitempty"`
	Partial       bool            `json:"partial"`
	SourceCount   int             `json:"source_count"`
	FilesRead     int             `json:"files_read"`
	Found         int             `json:"found"`
	Added         int             `json:"added"`
	ReservedUSD   float64         `json:"reserved_usd"`
	ActualUSD     *float64        `json:"actual_usd,omitempty"`
	EstimatedUSD  *float64        `json:"estimated_usd,omitempty"`
	PendingCharge bool            `json:"pending_charge"`
	Usage         *Usage          `json:"usage,omitempty"`
}

type InspectionReport struct {
	Inspection  Inspection   `json:"inspection"`
	Suggestions []Suggestion `json:"suggestions"`
}

type SuggestionEvidence struct {
	Kind      string `json:"kind"`
	ChannelID ID     `json:"channel_id,omitempty"`
	TaskID    ID     `json:"task_id,omitempty"`
	MessageID ID     `json:"message_id,omitempty"`
	FailureID ID     `json:"failure_id,omitempty"`
	Revision  int64  `json:"revision,omitempty"`
	Path      string `json:"path,omitempty"`
	Line      int    `json:"line,omitempty"`
	Text      string `json:"text"`
}

type SuggestionSource struct {
	Path      string   `json:"path"`
	Line      int      `json:"line"`
	StartLine int      `json:"start_line"`
	Lines     []string `json:"lines"`
}

type SuggestionStatus string

const (
	SuggestionPending  SuggestionStatus = "pending"
	SuggestionDeferred SuggestionStatus = "deferred"
	SuggestionIgnored  SuggestionStatus = "ignored"
	SuggestionAccepted SuggestionStatus = "accepted"
)

type SuggestionDiscovery struct {
	InspectionID ID        `json:"inspection_id"`
	BotID        ID        `json:"bot_id"`
	MemberID     ID        `json:"member_id"`
	ChannelID    ID        `json:"channel_id"`
	SeenAt       time.Time `json:"seen_at"`
}

type Suggestion struct {
	OriginalGrantID   ID     `json:"original_grant_id"`
	FirstInspectionID ID     `json:"first_inspection_id"`
	RootKey           string `json:"-"`
	InspectionTarget
	ID           ID                 `json:"id"`
	GrantID      ID                 `json:"grant_id"`
	InspectionID ID                 `json:"inspection_id"`
	Title        string             `json:"title"`
	Reason       string             `json:"reason"`
	Status       SuggestionStatus   `json:"status"`
	CreatedAt    time.Time          `json:"created_at"`
	LastSeenAt   time.Time          `json:"last_seen_at"`
	SeenCount    int                `json:"seen_count"`
	Version      int64              `json:"version"`
	Evidence     SuggestionEvidence `json:"evidence"`
	Until        *time.Time         `json:"until,omitempty"`
	TaskID       ID                 `json:"task_id,omitempty"`
	History      []SuggestionReview `json:"history"`
	Unavailable  string             `json:"unavailable,omitempty"`
}

type SuggestionAction struct {
	Action  string     `json:"action"`
	Version int64      `json:"version"`
	Until   *time.Time `json:"until,omitempty"`
}

type SuggestionReview struct {
	Action string     `json:"action"`
	At     time.Time  `json:"at"`
	Until  *time.Time `json:"until,omitempty"`
}

type InspectionService interface {
	InspectionGrants(context.Context) ([]InspectionGrant, error)
	GrantInspection(context.Context, InspectionTarget, Mutation) (InspectionGrant, error)
	RevokeInspection(context.Context, ID, Mutation) (InspectionGrant, error)
	InspectProject(context.Context, ID, Mutation) (Inspection, error)
	Inspections(context.Context, ID, PageQuery) (Page[Inspection], error)
	InspectionReport(context.Context, ID) (InspectionReport, error)
	Suggestions(context.Context, ID, SuggestionStatus, PageQuery) (Page[Suggestion], error)
	SuggestionDiscoveries(context.Context, ID, PageQuery) (Page[SuggestionDiscovery], error)
	SuggestionSource(context.Context, ID) (SuggestionSource, error)
	ReviewSuggestion(context.Context, ID, SuggestionAction, Mutation) (Suggestion, error)
}

type InspectionRoot struct {
	Path        string
	ResourceKey string
}

type InspectionReader interface {
	InspectionGrants() ([]InspectionGrant, error)
	InspectionGrant(ID) (InspectionGrant, error)
	ActiveInspectionGrant(ID, ID) (InspectionGrant, error)
	InspectionCapacity(grant ID) (running, full bool, err error)
	Inspection(ID) (Inspection, error)
	Inspections(ID, PageQuery) (Page[Inspection], error)
	InspectionReport(ID, time.Time) (InspectionReport, error)
	InspectionExclusions(Project) ([]InspectionRoot, error)
	InspectionSources(ID, *SuggestionEvidence) ([]SuggestionEvidence, bool, error)
	Suggestion(ID) (Suggestion, error)
	SuggestionDiscoveries(ID, PageQuery) (Page[SuggestionDiscovery], error)
	Suggestions(ID, SuggestionStatus, PageQuery, time.Time) (Page[Suggestion], error)
}

type InspectionTransaction interface {
	InsertInspectionGrant(InspectionGrant) error
	RevokeInspection(ID, time.Time) error
	InsertInspection(Inspection) error
	FinishInspection(Inspection, Turn) error
	RecoverInspections(time.Time) error
	SaveSuggestion(Suggestion) error
	RecordSuggestionDiscovery(ID, ID, time.Time) error
}
