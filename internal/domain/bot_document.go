package domain

import (
	"encoding/hex"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

type BotDocumentKind string

const (
	UserDocument        BotDocumentKind = "user"
	SoulDocument        BotDocumentKind = "soul"
	MemoryDocument      BotDocumentKind = "memory"
	MaxBotDocumentBytes                 = 64 << 10
)

type BotDocumentKey struct {
	Kind  BotDocumentKind `json:"kind"`
	BotID ID              `json:"bot_id,omitempty"`
}

func (k BotDocumentKey) RelativePath() string {
	if k.Kind == UserDocument && k.BotID == "" {
		return "user/USER.md"
	}
	if len(k.BotID) != 32 || (k.Kind != SoulDocument && k.Kind != MemoryDocument) {
		return ""
	}
	if _, err := hex.DecodeString(string(k.BotID)); err != nil {
		return ""
	}
	return filepath.Join("bots", string(k.BotID), strings.ToUpper(string(k.Kind))+".md")
}

func ValidateBotDocument(content string) error {
	if len(content) > MaxBotDocumentBytes || !utf8.ValidString(content) || strings.IndexByte(content, 0) >= 0 {
		return Problem{Code: Invalid, Message: "文档须为不超过 64 KiB 的 UTF-8 文本，不能含有空字符"}
	}
	return nil
}

type BotDocumentOrigin string

const (
	DocumentInitial  BotDocumentOrigin = "initial"
	DocumentDisk     BotDocumentOrigin = "disk"
	DocumentEditor   BotDocumentOrigin = "editor"
	DocumentRestore  BotDocumentOrigin = "restore"
	DocumentConflict BotDocumentOrigin = "conflict"
)

type BotDocument struct {
	BotDocumentKey
	Path            string            `json:"path"`
	Revision        string            `json:"revision"`
	InvalidBackup   string            `json:"invalid_backup,omitempty"`
	ParentRevision  string            `json:"parent_revision,omitempty"`
	RestoreRevision string            `json:"restore_revision,omitempty"`
	Content         string            `json:"content"`
	Missing         bool              `json:"missing,omitempty"`
	Origin          BotDocumentOrigin `json:"origin"`
	UpdatedAt       time.Time         `json:"updated_at"`
	Conflict        bool              `json:"conflict,omitempty"`
	File            DocumentFile      `json:"-"`
	Sequence        int64             `json:"-"`
}

type BotDocumentInput struct {
	BaseRevision    string  `json:"base_revision"`
	Content         *string `json:"content,omitempty"`
	RestoreRevision string  `json:"restore_revision,omitempty"`
	ResolveConflict bool    `json:"resolve_conflict,omitempty"`
}

type DocumentFile struct {
	Identity string
	SHA256   string
}

type DocumentWrite struct {
	Memory          *MemoryWrite `json:",omitempty"`
	Request         IdempotencyRecord
	BaseRevision    string
	Original        DocumentFile
	Candidate       *DocumentFile
	Content         string
	Missing         bool
	RestoreRevision string
}

type DocumentBackup struct {
	Sequence  int64
	Operation ID
	File      DocumentFile
}

type DocumentReader interface {
	BotDocumentVersion(BotDocumentKey, string) (BotDocument, error)
	BotDocumentVersions(BotDocumentKey, PageQuery) (Page[BotDocument], error)
	PendingDocumentWrite(BotDocumentKey) (*DocumentWrite, error)
	DocumentBackups(BotDocumentKey, int64, int) ([]DocumentBackup, error)
}

type DocumentTransaction interface {
	InsertDocumentVersion(BotDocument) error
	SaveDocumentWrite(BotDocumentKey, DocumentWrite) error
	FinishDocumentWrite(BotDocumentKey, ID) error
	SaveDocumentBackup(BotDocumentKey, DocumentBackup) error
}
