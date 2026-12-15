//go:build !darwin

package workspacefs

import (
	"context"

	"agentworkspace/internal/domain"
)

func CreateWorktreeVolume(context.Context, string, domain.ID, int64) (WorktreeVolume, error) {
	return WorktreeVolume{}, ErrWorktreeVolumeUnknown
}

func InspectWorktreeVolume(context.Context, string, domain.ID) (WorktreeVolume, error) {
	return WorktreeVolume{}, ErrWorktreeVolumeUnknown
}

func FenceUnlaunchedWorktreeVolume(context.Context, string, domain.ID) (WorktreeVolume, error) {
	return WorktreeVolume{}, ErrWorktreeVolumeUnknown
}

func SealWorktreeVolume(context.Context, string, domain.ID, string) (WorktreeVolume, error) {
	return WorktreeVolume{}, ErrWorktreeVolumeUnknown
}

func RecoverWorktreeVolume(context.Context, string, domain.ID, string) (WorktreeVolume, error) {
	return WorktreeVolume{}, ErrWorktreeVolumeUnknown
}

func UnmountWorktreeVolumeReview(context.Context, string, domain.ID, string) (WorktreeVolume, error) {
	return WorktreeVolume{}, ErrWorktreeVolumeUnknown
}

func MaterializeWorktreeVolume(context.Context, string, domain.ID, string, string, string) (WorktreeVolumeCheckout, error) {
	return WorktreeVolumeCheckout{}, ErrWorktreeVolumeUnknown
}

func MaterializeWorktreeVolumeFrom(context.Context, string, domain.ID, string, string, string, *WorktreeContinuation) (WorktreeVolumeCheckout, error) {
	return WorktreeVolumeCheckout{}, ErrWorktreeVolumeUnknown
}

func InspectWritableWorktreeVolumeCheckout(context.Context, string, domain.ID, string) (WorktreeVolumeCheckout, error) {
	return WorktreeVolumeCheckout{}, ErrWorktreeVolumeUnknown
}

func VisitWorktreeVolumeDiff(context.Context, string, domain.ID, string, bool, func(WorktreeVolumeSnapshot, WorktreeDiff) error) (WorktreeVolumeSnapshot, error) {
	return WorktreeVolumeSnapshot{}, ErrWorktreeVolumeUnknown
}

func InspectWorktreeVolumeSnapshot(context.Context, string, domain.ID, string) (WorktreeVolumeSnapshot, error) {
	return WorktreeVolumeSnapshot{}, ErrWorktreeVolumeUnknown
}

func WorktreeVolumeSourceBranch(context.Context, string) (string, error) {
	return "", ErrWorktreeVolumeUnknown
}

func PrepareWorktreeVolumeCommit(context.Context, string, string, domain.ID, string, string, domain.WorktreeApplication) (string, error) {
	return "", ErrWorktreeVolumeUnknown
}

func InspectWorktreeVolumeDiscard(context.Context, string, domain.ID, domain.WorktreeVolumeRecord) (WorktreeDiscardInventory, error) {
	return WorktreeDiscardInventory{}, ErrWorktreeVolumeUnknown
}

func DiscardWorktreeVolume(context.Context, string, domain.ID, domain.WorktreeVolumeRecord, WorktreeDiscardTarget) error {
	return ErrWorktreeVolumeUnknown
}
