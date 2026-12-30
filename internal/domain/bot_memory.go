package domain

import "time"

type MemoryItem struct {
	Private        bool          `json:"private,omitempty"`
	Source         *MemorySource `json:"source,omitempty"`
	Revoked        bool          `json:"revoked,omitempty"`
	ID             ID            `json:"id"`
	Content        string        `json:"content,omitempty"`
	ProjectID      ID            `json:"project_id,omitempty"`
	ChannelID      ID            `json:"channel_id,omitempty"`
	ExpiresAt      *time.Time    `json:"expires_at,omitempty"`
	Origin         string        `json:"origin"`
	SourceRevision string        `json:"source_revision"`
	UpdatedAt      time.Time     `json:"updated_at"`
	Issue          string        `json:"issue,omitempty"`
}

type BotMemory struct {
	Organization []MemorySuggestion `json:"organization,omitempty"`
	BotID        ID                 `json:"bot_id"`
	Revision     string             `json:"revision"`
	Items        []MemoryItem       `json:"items"`
	Conflict     bool               `json:"conflict,omitempty"`
	CanUndo      bool               `json:"can_undo,omitempty"`
}

type MemorySuggestion struct {
	ID     ID     `json:"id"`
	Reason string `json:"reason"`
	KeepID ID     `json:"keep_id,omitempty"`
}

type MemoryAction struct {
	Private       *bool              `json:"private,omitempty"`
	ScheduleRunID ID                 `json:"-"`
	Selections    []MemorySuggestion `json:"selections,omitempty"`
	CandidateID   ID                 `json:"candidate_id,omitempty"`
	ConfirmGlobal bool               `json:"confirm_global,omitempty"`
	BaseRevision  string             `json:"base_revision"`
	Action        string             `json:"action"`
	ID            ID                 `json:"id,omitempty"`
	Content       string             `json:"content,omitempty"`
	ProjectID     ID                 `json:"project_id,omitempty"`
	ChannelID     ID                 `json:"channel_id,omitempty"`
	ExpiresAt     *time.Time         `json:"expires_at,omitempty"`
}

type MemoryEntry struct {
	MemoryItem
	Marker             ID `json:",omitempty"`
	Start, End         int
	BodyStart, BodyEnd int
}

type MemoryIndex struct {
	UndoOrganization *MemoryOrganization `json:",omitempty"`
	Entries          []MemoryEntry
	Broken           bool
	UndoRevision     string
	UndoID           ID
}

type MemoryOrganization struct {
	At         time.Time
	Selections []MemorySuggestion
}

type MemoryWrite struct {
	Organization *MemoryOrganization `json:",omitempty"`
	CandidateID  ID                  `json:",omitempty"`
	PreviousID   ID
	Entry        *MemoryEntry
}

type MemoryReader interface {
	ExperienceMemorySources([]ID) (map[ID]ExperienceMemorySource, error)
	MemoryCandidate(ID, ID) (MemoryCandidate, error)
	ApprovedMemorySource(ID, ID) (*MemorySource, error)
	MemoryCandidates(ID, string, PageQuery) (MemoryCandidatePage, error)
	MemoryIndexed(ID) (bool, error)
	MemoryIndex(ID, string) (MemoryIndex, error)
	MemoryGuards(ID) ([]MemoryItem, error)
}

type MemoryTransaction interface {
	InsertExperienceMemorySource(ID, ExperienceMemorySource) error
	InsertMemoryCandidate(MemoryCandidate) error
	ReviewMemoryCandidate(bot, candidate, memory ID, at time.Time) error
	InsertMemoryIndex(ID, string, MemoryIndex) error
	SaveMemoryGuard(ID, string, string, MemoryEntry) error
}
