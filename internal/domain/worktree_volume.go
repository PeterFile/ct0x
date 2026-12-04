package domain

type WorktreeVolumeExecutionProvider interface {
	GatedLaunchProvider
	SupportsWorktreeVolumeExecution(providerID string) bool
}

type WorktreeVolumeExecution struct {
	Generation   string `json:"generation"`
	VolumeUUID   string `json:"volume_uuid"`
	RootIdentity string `json:"root_identity"`
	WritableRoot string `json:"writable_root"`
	ReviewRoot   string `json:"review_root"`
}

type WorktreeVolumeLease struct {
	Generation string          `json:"generation"`
	ScopeHash  string          `json:"scope_hash"`
	Control    ProcessIdentity `json:"control"`
	Worker     ProcessIdentity `json:"worker"`
}

type WorktreeVolumeLaunchStopped struct {
	Generation string           `json:"generation"`
	ScopeHash  string           `json:"scope_hash"`
	Control    ProcessIdentity  `json:"control"`
	Worker     *ProcessIdentity `json:"worker,omitempty"`
}

type WorktreeVolumeRecord struct {
	WorktreeVolumeExecution
	TurnID          ID                   `json:"turn_id"`
	Source          string               `json:"source"`
	ResourceKey     string               `json:"resource_key,omitempty"`
	Branch          string               `json:"branch"`
	BaseCommit      string               `json:"base_commit"`
	LaunchInvoked   bool                 `json:"launch_invoked,omitempty"`
	LaunchScopeHash string               `json:"launch_scope_hash,omitempty"`
	ObservedLease   *WorktreeVolumeLease `json:"observed_lease,omitempty"`
	Lease           *WorktreeVolumeLease `json:"lease,omitempty"`
	Fence           string               `json:"fence,omitempty"`
	Snapshot        string               `json:"snapshot,omitempty"`
	Tree            string               `json:"tree,omitempty"`
	HasChanges      bool                 `json:"has_changes,omitempty"`
}
