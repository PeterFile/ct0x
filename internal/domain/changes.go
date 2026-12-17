package domain

import "time"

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
	Attribution string `json:"attribution,omitempty"`
	Additions   int    `json:"additions"`
	Deletions   int    `json:"deletions"`
	Binary      bool   `json:"binary,omitempty"`
	Preexisting *bool  `json:"preexisting,omitempty"`
	Partial     bool   `json:"partial,omitempty"`
	Patch       string `json:"-"`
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
