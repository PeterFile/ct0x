package domain

import "time"

type DirectMemoryAction string

const (
	MemoryPass       DirectMemoryAction = "pass"
	MemoryReferences DirectMemoryAction = "references"
	MemoryAdd        DirectMemoryAction = "add"
	MemoryEdit       DirectMemoryAction = "edit"
	MemoryProtect    DirectMemoryAction = "protect"
	MemoryRemove     DirectMemoryAction = "remove"
)

type DirectMemoryInput struct {
	Content string `json:"content"`
	ReplyID ID     `json:"reply_id,omitempty"`
}

type DirectMemoryConfirmation struct {
	Content      string `json:"content"`
	PreviewID    string `json:"preview_id"`
	BaseRevision string `json:"base_revision"`
	ID           ID     `json:"id,omitempty"`
}

type DirectMemoryReceipt struct {
	ChatID    ID                 `json:"chat_id"`
	BotID     ID                 `json:"bot_id"`
	Action    DirectMemoryAction `json:"action"`
	PreviewID string             `json:"preview_id"`
	Revision  string             `json:"revision"`
	ID        ID                 `json:"id,omitempty"`
}

type DirectMemoryPreview struct {
	ChatID       ID                      `json:"chat_id"`
	BotID        ID                      `json:"bot_id"`
	Action       DirectMemoryAction      `json:"action"`
	BaseRevision string                  `json:"base_revision,omitempty"`
	PreviewID    string                  `json:"preview_id,omitempty"`
	Content      string                  `json:"content,omitempty"`
	Private      bool                    `json:"private,omitempty"`
	ProjectID    ID                      `json:"project_id,omitempty"`
	Matches      []DirectMemoryMatch     `json:"matches,omitempty"`
	ReplyID      ID                      `json:"reply_id,omitempty"`
	References   []DirectMemoryReference `json:"references,omitempty"`
	Hidden       int                     `json:"hidden,omitempty"`
}

type DirectMemoryMatch struct {
	ID        ID         `json:"id"`
	Content   string     `json:"content"`
	Private   bool       `json:"private,omitempty"`
	ProjectID ID         `json:"project_id,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

type MemoryReferenceKey struct {
	Kind     BotDocumentKind `json:"kind"`
	ItemID   ID              `json:"item_id,omitempty"`
	Revision string          `json:"revision"`
}

type DirectMemoryReference struct {
	MemoryReferenceKey
	Content   string     `json:"content"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

type DirectMemoryRecord struct {
	ReplyID    ID
	References []MemoryReferenceKey
}
