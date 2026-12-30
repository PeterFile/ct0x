package domain

import (
	"io"
	"time"
)

type ArtifactChunk struct {
	Hash string
	Size int64
}

type ArtifactResource struct {
	Path        string          `json:"path"`
	Size        int64           `json:"size"`
	Digest      string          `json:"digest,omitempty"`
	Unavailable string          `json:"unavailable,omitempty"`
	Chunks      []ArtifactChunk `json:"-"`
}

type ArtifactVersion struct {
	Scope
	ID               ID                 `json:"id"`
	ArtifactID       ID                 `json:"artifact_id"`
	ChannelName      string             `json:"channel_name,omitempty"`
	SubareaID        ID                 `json:"subarea_id,omitempty"`
	TaskID           ID                 `json:"task_id,omitempty"`
	TaskTitle        string             `json:"task_title,omitempty"`
	RunID            ID                 `json:"run_id"`
	MemberID         ID                 `json:"member_id"`
	MemberName       string             `json:"member_name,omitempty"`
	TriggerSubareaID ID                 `json:"trigger_subarea_id,omitempty"`
	TriggerMessageID ID                 `json:"trigger_message_id,omitempty"`
	ReplyMessageID   ID                 `json:"reply_message_id,omitempty"`
	RepositoryID     ID                 `json:"repository_id,omitempty"`
	RepositoryName   string             `json:"repository_name,omitempty"`
	TreeID           ID                 `json:"tree_id,omitempty"`
	FileKey          string             `json:"file_key,omitempty"`
	Source           string             `json:"source"`
	Attribution      string             `json:"attribution,omitempty"`
	Path             string             `json:"path"`
	OldPath          string             `json:"old_path,omitempty"`
	CreatedAt        time.Time          `json:"created_at"`
	Size             int64              `json:"size"`
	Digest           string             `json:"digest,omitempty"`
	Unavailable      string             `json:"unavailable,omitempty"`
	Deleted          bool               `json:"deleted,omitempty"`
	Version          int                `json:"version"`
	Private          bool               `json:"private,omitempty"`
	Resources        []ArtifactResource `json:"resources,omitempty"`
	RootKey          string             `json:"-"`
	PreviousRootKey  string             `json:"-"`
	PreviousDigest   string             `json:"-"`
	Chunks           []ArtifactChunk    `json:"-"`
	Created          bool               `json:"-"`
}

type ArtifactContent struct {
	Path       string
	Size       int64
	WriteRange func(out io.Writer, offset, length int64) error
}

type ArtifactQuery struct {
	PageQuery
	ArtifactID   ID
	RunID        ID
	TaskID       ID
	MemberID     ID
	RepositoryID ID
	FileKey      string
	Query        string
}
