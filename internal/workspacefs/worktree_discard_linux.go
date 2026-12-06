package workspacefs

import (
	"os"

	"golang.org/x/sys/unix"
)

func worktreeDiscardMount(path string, _ os.FileInfo) (uint64, error) {
	var stat unix.Statx_t
	err := unix.Statx(unix.AT_FDCWD, path, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_MNT_ID, &stat)
	if err != nil || stat.Mask&unix.STATX_MNT_ID == 0 || stat.Mnt_id == 0 {
		return 0, ErrWorktreeDiscardMount
	}
	return stat.Mnt_id, nil
}

func restoreDiscardWorktree(from, to string) error {
	return unix.Renameat2(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_NOREPLACE)
}
