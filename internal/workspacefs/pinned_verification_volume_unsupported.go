//go:build unix && !darwin

package workspacefs

import (
	"context"

	"agentworkspace/internal/domain"
)

func SealWorktreeVolumeVerification(context.Context, string, string, PinnedVerificationBinding, domain.WorktreeVolumeRecord) (PinnedVerificationRef, error) {
	return PinnedVerificationRef{}, ErrWorktreeVolumeUnknown
}
