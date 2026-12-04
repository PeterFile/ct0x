package workspacefs

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"agentworkspace/internal/domain"
)

func FenceUnlaunchedWorktreeVolume(ctx context.Context, parent string, attemptID domain.ID) (WorktreeVolume, error) {
	return fenceUnlaunchedWorktreeVolume(ctx, parent, attemptID, darwinWorktreeVolumeDriver{run: runWorktreeVolumeTool})
}

func fenceUnlaunchedWorktreeVolume(ctx context.Context, parent string, attemptID domain.ID, driver worktreeVolumeDriver) (WorktreeVolume, error) {
	absent := WorktreeVolume{AttemptID: attemptID, Mount: WorktreeVolumeNotMounted, Fence: WorktreeVolumeUnexposedUnmounted}
	if !worktreeID.MatchString(string(attemptID)) {
		return WorktreeVolume{}, ErrPath
	}
	if err := ctx.Err(); err != nil {
		return WorktreeVolume{}, err
	}
	if _, err := os.Lstat(filepath.Join(parent, "volume-"+string(attemptID))); errors.Is(err, os.ErrNotExist) {
		return absent, nil
	} else if err != nil {
		return WorktreeVolume{}, errors.Join(ErrWorktreeVolumeUnknown, err)
	}
	control, err := openVolumeControl(parent, attemptID, true, driver)
	if err != nil {
		return WorktreeVolume{}, err
	}
	defer control.lock.Close()
	volume := control.receipt()
	if volume.Generation == "" {
		return absent, nil
	}
	if volume.Phase == WorktreeVolumeCreating {
		mount, _, err := control.driver.observe(ctx, volume)
		if err != nil || mount != WorktreeVolumeNotMounted {
			return volume, errors.Join(ErrWorktreeVolumeUnknown, err)
		}
		volume.Mount, volume.Fence = mount, WorktreeVolumeUnexposedUnmounted
		return volume, nil
	}
	volume, uuid, err := control.observe(ctx)
	if err != nil {
		return volume, err
	}
	switch volume.Mount {
	case WorktreeVolumeNotMounted:
		if volume.Fence == "" {
			volume.Fence = WorktreeVolumeUnexposedUnmounted
		}
		return volume, nil
	case WorktreeVolumeWriteMount:
		if volume.Phase == WorktreeVolumeDetached {
			control.state.UUID = uuid
		}
		if err := control.setPhase(WorktreeVolumeSealing); err != nil {
			return volume, err
		}
		if err := control.driver.detach(ctx, volume.WritablePath); err != nil {
			return control.afterDetachError(ctx, WorktreeVolumeWriteMount, err)
		}
		volume, _, err = control.observe(ctx)
		if err != nil || volume.Mount != WorktreeVolumeNotMounted {
			return volume, errors.Join(ErrWorktreeVolumeUnknown, err)
		}
		control.state.Fence = WorktreeVolumeOrdinaryDetach
		if err := control.setPhase(WorktreeVolumeSealed); err != nil {
			return volume, err
		}
		volume.Phase, volume.Fence = WorktreeVolumeSealed, WorktreeVolumeOrdinaryDetach
		return volume, nil
	default:
		return volume, ErrWorktreeVolumeUnknown
	}
}
