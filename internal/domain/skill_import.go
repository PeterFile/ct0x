package domain

import "time"

type SkillSourceHead struct {
	ID         ID
	Commit     string
	ObservedAt time.Time
}

type SkillImportKind string

const (
	LocalSkillImport SkillImportKind = "local"
	GitSkillImport   SkillImportKind = "git"
)

type SkillImportSource struct {
	Kind     SkillImportKind `json:"kind"`
	Location string          `json:"location"`
	Ref      string          `json:"ref,omitempty"`
	Subdir   string          `json:"subdir,omitempty"`
}

type SkillPreviewInput struct {
	SkillImportSource
	ProjectID  ID `json:"project_id,omitempty"`
	SnapshotID ID `json:"snapshot_id,omitempty"`
}

type SkillPreviewItem struct {
	Skill             SkillSnapshot `json:"skill"`
	CurrentID         ID            `json:"current_id,omitempty"`
	CurrentCommit     string        `json:"current_commit,omitempty"`
	DirectoryRevision string        `json:"directory_revision,omitempty"`
}

type SkillImportPreview struct {
	SkillImportSource
	Commit string             `json:"commit,omitempty"`
	Items  []SkillPreviewItem `json:"items"`
}

type SkillImportSelection struct {
	SnapshotID        ID      `json:"snapshot_id"`
	Name              string  `json:"name"`
	ContentSHA256     string  `json:"content_sha256"`
	CurrentID         ID      `json:"current_id,omitempty"`
	CurrentCommit     string  `json:"current_commit,omitempty"`
	DirectoryRevision *string `json:"directory_revision,omitempty"`
}

type SkillImportInput struct {
	SkillPreviewInput
	Commit     string                 `json:"commit,omitempty"`
	Items      []SkillImportSelection `json:"items"`
	WatchLocal *bool                  `json:"watch_local,omitempty"`
}

type SkillWatchState string

const (
	SkillWatching    SkillWatchState = "watching"
	SkillUpdate      SkillWatchState = "update"
	SkillUnavailable SkillWatchState = "unavailable"
)

type SkillWatchInput struct {
	ProjectID ID    `json:"project_id,omitempty"`
	Enabled   *bool `json:"enabled"`
}

type LocalSkillWatch struct {
	SnapshotID     ID
	DirectoryID    string
	Generation     int64
	ObservedSHA256 *string
}

func (w LocalSkillWatch) State(contentSHA256 string) SkillWatchState {
	switch {
	case w.ObservedSHA256 == nil:
		return ""
	case *w.ObservedSHA256 == "":
		return SkillUnavailable
	case *w.ObservedSHA256 != contentSHA256:
		return SkillUpdate
	default:
		return SkillWatching
	}
}

type WatchedSkill struct {
	LocalSkillWatch
	ProjectID ID
	SourceURI string
	Source    SkillImportSource
}

type SkillVersions struct {
	SkillImportSource
	CurrentID     ID     `json:"current_id"`
	CurrentCommit string `json:"current_commit,omitempty"`
	Page[SkillSnapshot]
}

type SkillRollbackInput struct {
	ProjectID     ID     `json:"project_id,omitempty"`
	CurrentID     ID     `json:"current_id"`
	CurrentCommit string `json:"current_commit,omitempty"`
}
