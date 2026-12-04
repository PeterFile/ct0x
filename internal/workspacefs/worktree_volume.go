package workspacefs

import (
	"errors"

	"agentworkspace/internal/domain"
)

var (
	ErrWorktreeVolumeBusy    = errors.New("工作树卷仍在使用，已保留写入保护")
	ErrWorktreeVolumeUnknown = errors.New("无法确认工作树卷状态，需保留写入保护")
	ErrWorktreeVolumeChanged = errors.New("工作树卷身份不匹配")
)

type WorktreeVolumePhase string

const (
	WorktreeVolumeCreating WorktreeVolumePhase = "creating"
	WorktreeVolumeDetached WorktreeVolumePhase = "detached"
	WorktreeVolumeWritable WorktreeVolumePhase = "writable"
	WorktreeVolumeSealing  WorktreeVolumePhase = "sealing"
	WorktreeVolumeSealed   WorktreeVolumePhase = "sealed"
	WorktreeVolumeReview   WorktreeVolumePhase = "review"
)

type WorktreeVolumeMount string

const (
	WorktreeVolumeNotMounted WorktreeVolumeMount = "unmounted"
	WorktreeVolumeWriteMount WorktreeVolumeMount = "read_write"
	WorktreeVolumeReadMount  WorktreeVolumeMount = "read_only"
)

type WorktreeVolumeFence string

const (
	WorktreeVolumeOrdinaryDetach     WorktreeVolumeFence = "ordinary_detach"
	WorktreeVolumeObservedDetached   WorktreeVolumeFence = "observed_detached"
	WorktreeVolumeUnexposedUnmounted WorktreeVolumeFence = "unexposed_unmounted"
)

type WorktreeVolume struct {
	AttemptID    domain.ID           `json:"attempt_id"`
	Generation   string              `json:"generation"`
	VolumeUUID   string              `json:"volume_uuid,omitempty"`
	ImagePath    string              `json:"image_path"`
	WritablePath string              `json:"writable_path"`
	ReviewPath   string              `json:"review_path"`
	Phase        WorktreeVolumePhase `json:"phase"`
	Mount        WorktreeVolumeMount `json:"mount,omitempty"`
	Fence        WorktreeVolumeFence `json:"fence,omitempty"`
}

type WorktreeVolumeCheckout struct {
	Volume       WorktreeVolume `json:"volume"`
	WorktreePath string         `json:"worktree_path"`
	MirrorPath   string         `json:"mirror_path"`
	BaseCommit   string         `json:"base_commit"`
	RootIdentity string         `json:"root_identity"`
}

type WorktreeVolumeSnapshot struct {
	WorktreeVolumeCheckout
	Head             string   `json:"head"`
	Tree             string   `json:"tree"`
	Patch            string   `json:"patch"`
	Paths            []string `json:"paths"`
	SnapshotIdentity string   `json:"snapshot_identity"`
}
