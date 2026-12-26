package domain

import "time"

type MemoryItem struct {
	ID             ID         `json:"id"`
	Content        string     `json:"content,omitempty"`
	ProjectID      ID         `json:"project_id,omitempty"`
	ChannelID      ID         `json:"channel_id,omitempty"`
	ExpiresAt      *time.Time `json:"expires_at,omitempty"`
	Origin         string     `json:"origin"`
	SourceRevision string     `json:"source_revision"`
	UpdatedAt      time.Time  `json:"updated_at"`
	Issue          string     `json:"issue,omitempty"`
}

type BotMemory struct {
	BotID    ID           `json:"bot_id"`
	Revision string       `json:"revision"`
	Items    []MemoryItem `json:"items"`
	Conflict bool         `json:"conflict,omitempty"`
	CanUndo  bool         `json:"can_undo,omitempty"`
}

type MemoryAction struct {
	BaseRevision string     `json:"base_revision"`
	Action       string     `json:"action"`
	ID           ID         `json:"id,omitempty"`
	Content      string     `json:"content,omitempty"`
	ProjectID    ID         `json:"project_id,omitempty"`
	ChannelID    ID         `json:"channel_id,omitempty"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
}

type MemoryEntry struct {
	MemoryItem
	Marker             ID `json:",omitempty"`
	Start, End         int
	BodyStart, BodyEnd int
}

type MemoryIndex struct {
	Entries      []MemoryEntry
	Broken       bool
	UndoRevision string
	UndoID       ID
}

type MemoryWrite struct {
	PreviousID ID
	Entry      *MemoryEntry
}

type MemoryReader interface {
	MemoryIndexed(ID) (bool, error)
	MemoryIndex(ID, string) (MemoryIndex, error)
	MemoryGuards(ID) ([]MemoryItem, error)
}

type MemoryTransaction interface {
	InsertMemoryIndex(ID, string, MemoryIndex) error
	SaveMemoryGuard(ID, string, string, MemoryEntry) error
}
