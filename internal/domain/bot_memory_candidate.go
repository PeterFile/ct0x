package domain

import (
	"strings"
	"time"
)

const (
	MemoryCandidatePending  = "pending"
	MemoryCandidateApproved = "approved"
	MemoryCandidateRejected = "rejected"

	MaxMemoryCandidateBytes = 8 << 10
	MaxMemorySourceBytes    = 2 << 10
)

type MemorySource struct {
	CandidateID ID        `json:"candidate_id"`
	ProjectID   ID        `json:"project_id"`
	ChannelID   ID        `json:"channel_id"`
	MemberID    ID        `json:"member_id"`
	TurnID      ID        `json:"turn_id"`
	MessageID   ID        `json:"message_id,omitempty"`
	Source      string    `json:"source"`
	CreatedAt   time.Time `json:"created_at"`
}

type MemoryCandidate struct {
	MemorySource
	BotID      ID         `json:"bot_id"`
	Content    string     `json:"content"`
	Status     string     `json:"status"`
	ReviewedAt *time.Time `json:"reviewed_at,omitempty"`
	MemoryID   ID         `json:"memory_id,omitempty"`
}

type MemoryCandidatePage struct {
	Page[MemoryCandidate]
	PendingCount int `json:"pending_count"`
}

func ValidateMemoryCandidate(content, source string) error {
	if len(content) > MaxMemoryCandidateBytes || strings.TrimSpace(content) == "" || ValidateBotDocument(content) != nil {
		return Problem{Code: Invalid, Message: "候选记忆须为非空 UTF-8 文本，不能含有空字符或超过 8 KiB"}
	}
	if len(source) > MaxMemorySourceBytes || strings.TrimSpace(source) == "" || ValidateBotDocument(source) != nil {
		return Problem{Code: Invalid, Message: "出处须为非空 UTF-8 文本，不能含有空字符或超过 2 KiB"}
	}
	return nil
}
