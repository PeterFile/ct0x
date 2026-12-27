package domain

import (
	"context"
	"time"
)

type LiveChangeAction string

const (
	LiveChangeEditing  LiveChangeAction = "editing"
	LiveChangeEdited   LiveChangeAction = "edited"
	LiveChangeCreating LiveChangeAction = "creating"
	LiveChangeCreated  LiveChangeAction = "created"
	LiveChangeDeleting LiveChangeAction = "deleting"
	LiveChangeDeleted  LiveChangeAction = "deleted"
	LiveChangeReverted LiveChangeAction = "reverted"
)

type DiffPreviewLine struct {
	Kind    string `json:"kind"`
	OldLine int    `json:"old_line,omitempty"`
	NewLine int    `json:"new_line,omitempty"`
	Text    string `json:"text"`
}

type DiffPreview struct {
	StartLine int               `json:"start_line,omitempty"`
	Lines     []DiffPreviewLine `json:"lines,omitempty"`
	Truncated bool              `json:"truncated,omitempty"`
}

type WorkspaceFileChange struct {
	Source         string           `json:"source,omitempty"`
	TreeID         ID               `json:"tree_id,omitempty"`
	RepositoryID   ID               `json:"repository_id,omitempty"`
	RepositoryName string           `json:"repository_name,omitempty"`
	Key            string           `json:"key"`
	Path           string           `json:"path"`
	OldPath        string           `json:"old_path,omitempty"`
	Action         LiveChangeAction `json:"action"`
	Additions      int              `json:"additions"`
	Deletions      int              `json:"deletions"`
	Binary         bool             `json:"binary,omitempty"`
	Partial        bool             `json:"partial,omitempty"`
	RunID          ID               `json:"run_id,omitempty"`
	Preview        *DiffPreview     `json:"preview,omitempty"`
}

type WorkspaceChanges struct {
	ProjectID  ID                    `json:"project_id"`
	IsGit      bool                  `json:"is_git"`
	Branch     string                `json:"branch,omitempty"`
	Live       bool                  `json:"live"`
	TurnID     ID                    `json:"turn_id,omitempty"`
	MemberID   ID                    `json:"member_id,omitempty"`
	MemberName string                `json:"member_name,omitempty"`
	Sequence   uint64                `json:"sequence"`
	Files      []WorkspaceFileChange `json:"files"`
	Partial    bool                  `json:"partial,omitempty"`
}

type ChangeFilePage struct {
	WorktreeDiffPage
	File      *WorkspaceFileChange `json:"file,omitempty"`
	Content   *string              `json:"content,omitempty"`
	Truncated bool                 `json:"truncated,omitempty"`
}

type WorkspaceFileContent struct {
	Path      string `json:"path"`
	Content   string `json:"content,omitempty"`
	Patch     string `json:"patch,omitempty"`
	Binary    bool   `json:"binary,omitempty"`
	Deleted   bool   `json:"deleted,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	Partial   bool   `json:"partial,omitempty"`
}

type WorkspaceChangesBus interface {
	SubscribeWorkspaceChanges(context.Context, ID) (<-chan struct{}, error)
	WorkspaceChangesSnapshot(ID) (WorkspaceChanges, bool)
}

type ChangesQuery struct {
	PageQuery
	RunID      ID
	TaskID     ID
	MessageIDs []ID
}

type ProjectFileVersion struct {
	RunID       ID
	MemberName  string
	Version     string
	BeforeStart bool
}

type FileChange struct {
	WorktreeDiffFile
	BaseCommit     string                   `json:"base_commit,omitempty"`
	Revision       string                   `json:"revision,omitempty"`
	TreeID         ID                       `json:"tree_id,omitempty"`
	RepositoryID   ID                       `json:"repository_id,omitempty"`
	WorktreeState  WorktreeState            `json:"worktree_state,omitempty"`
	Application    WorktreeApplicationState `json:"application,omitempty"`
	Branch         string                   `json:"branch,omitempty"`
	Continuation   *WorktreeDestination     `json:"continuation,omitempty"`
	RepositoryName string                   `json:"repository_name,omitempty"`
	Attribution    string                   `json:"attribution,omitempty"`
	Additions      int                      `json:"additions"`
	Deletions      int                      `json:"deletions"`
	Binary         bool                     `json:"binary,omitempty"`
	Preexisting    *bool                    `json:"preexisting,omitempty"`
	Partial        bool                     `json:"partial,omitempty"`
	Patch          string                   `json:"-"`
}

type WorktreeDestination struct {
	AttemptID   ID                       `json:"attempt_id"`
	Application WorktreeApplicationState `json:"application"`
	Branch      string                   `json:"branch"`
}

type RunChanges struct {
	Scope
	RunID            ID                       `json:"run_id"`
	ChannelName      string                   `json:"channel_name,omitempty"`
	TaskTitle        string                   `json:"task_title,omitempty"`
	RunState         RunState                 `json:"run_state"`
	AttemptID        ID                       `json:"attempt_id"`
	TaskID           ID                       `json:"task_id"`
	MemberID         ID                       `json:"member_id"`
	MemberName       string                   `json:"member_name"`
	TriggerMessageID ID                       `json:"trigger_message_id"`
	ReplyMessageID   ID                       `json:"reply_message_id,omitempty"`
	CreatedAt        time.Time                `json:"created_at"`
	Source           string                   `json:"source"`
	Attribution      string                   `json:"attribution,omitempty"`
	BaseCommit       string                   `json:"base_commit,omitempty"`
	Revision         string                   `json:"revision,omitempty"`
	WorktreeState    WorktreeState            `json:"worktree_state,omitempty"`
	Application      WorktreeApplicationState `json:"application,omitempty"`
	Branch           string                   `json:"branch,omitempty"`
	Continuation     *WorktreeDestination     `json:"continuation,omitempty"`
	Files            []FileChange             `json:"files"`
	Partial          bool                     `json:"partial,omitempty"`
}
