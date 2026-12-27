package domain

import "time"

type PublicationAction string

const (
	PublicationPush    PublicationAction = "push"
	PublicationCreate  PublicationAction = "create"
	PublicationMerge   PublicationAction = "merge"
	PublicationRefresh PublicationAction = "refresh"
	PublicationImport  PublicationAction = "import"
)

type PublishedTree struct {
	AttemptID ID     `json:"attempt_id"`
	Revision  string `json:"revision"`
	Parent    string `json:"parent"`
	Tree      string `json:"tree"`
}

type WorktreePublication struct {
	Scope
	TaskID        ID                `json:"task_id"`
	TaskRevision  int64             `json:"task_revision"`
	AttemptID     ID                `json:"attempt_id"`
	Revision      string            `json:"revision"`
	RepositoryKey string            `json:"repository_key"`
	Repository    string            `json:"repository"`
	RepositoryID  string            `json:"repository_id,omitempty"`
	Base          string            `json:"base"`
	Branch        string            `json:"branch"`
	Parent        string            `json:"parent"`
	SourceHead    string            `json:"source_head,omitempty"`
	Tree          string            `json:"tree"`
	Head          string            `json:"head"`
	Title         string            `json:"title"`
	PublishedHead string            `json:"published_head,omitempty"`
	PublishedTree *PublishedTree    `json:"published_tree,omitempty"`
	RemoteHead    string            `json:"remote_head,omitempty"`
	RemoteBase    string            `json:"remote_base,omitempty"`
	PullRequest   int               `json:"pull_request,omitempty"`
	PRState       string            `json:"pr_state,omitempty"`
	CI            string            `json:"ci,omitempty"`
	Review        string            `json:"review,omitempty"`
	Unresolved    int               `json:"unresolved"`
	MergeState    string            `json:"merge_state,omitempty"`
	MergeMethod   string            `json:"merge_method,omitempty"`
	PreflightOnly bool              `json:"preflight_only,omitempty"`
	CanMerge      bool              `json:"can_merge"`
	Action        PublicationAction `json:"action,omitempty"`
	Status        string            `json:"status"`
	Message       string            `json:"message,omitempty"`
	Version       int64             `json:"version"`
	UpdatedAt     time.Time         `json:"updated_at,omitzero"`
}

type PublicationView struct {
	WorktreePublication
	PublishedHeadTreeID ID                `json:"published_head_tree_id,omitempty"`
	Preview             PublicationAction `json:"preview,omitempty"`
	Confirmation        string            `json:"confirmation,omitempty"`
	Imported            int               `json:"imported"`
}

type PublicationInput struct {
	Action       PublicationAction `json:"action"`
	Confirmation string            `json:"confirmation,omitempty"`
}
