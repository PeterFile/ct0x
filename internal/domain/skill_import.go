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
	Skill         SkillSnapshot `json:"skill"`
	CurrentID     ID            `json:"current_id,omitempty"`
	CurrentCommit string        `json:"current_commit,omitempty"`
}

type SkillImportPreview struct {
	SkillImportSource
	Commit string             `json:"commit,omitempty"`
	Items  []SkillPreviewItem `json:"items"`
}

type SkillImportSelection struct {
	SnapshotID    ID     `json:"snapshot_id"`
	Name          string `json:"name"`
	ContentSHA256 string `json:"content_sha256"`
	CurrentID     ID     `json:"current_id,omitempty"`
	CurrentCommit string `json:"current_commit,omitempty"`
}

type SkillImportInput struct {
	SkillPreviewInput
	Commit string                 `json:"commit,omitempty"`
	Items  []SkillImportSelection `json:"items"`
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
