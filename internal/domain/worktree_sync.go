package domain

type WorktreeSyncInput struct {
	Revision     string `json:"revision"`
	MergeVersion string `json:"merge_version"`
}

type WorktreeSyncResult struct {
	AttemptID      ID     `json:"attempt_id"`
	RepositoryID   ID     `json:"repository_id"`
	PreviousTreeID ID     `json:"previous_tree_id"`
	TreeID         ID     `json:"tree_id"`
	TargetCommit   string `json:"target_commit"`
	Revision       string `json:"revision"`
}

type WorktreeSyncStatus string

const (
	WorktreeSyncPending    WorktreeSyncStatus = "pending"
	WorktreeSyncCurrent    WorktreeSyncStatus = "current"
	WorktreeSyncSuperseded WorktreeSyncStatus = "superseded"
)

type WorktreeSync struct {
	WorktreeSyncResult
	Worktree Worktree           `json:"worktree"`
	Status   WorktreeSyncStatus `json:"status"`
}

type WorktreeSyncRecord struct {
	WorktreeSync
	Scope
	TaskID           ID
	TaskRevision     int64
	OriginalTreeID   ID
	OriginalKey      string
	PreviousKey      string
	PreviousRevision string
	SourceKey        string
	RootKey          string
	Merge            WorktreeMergeBinding
}
