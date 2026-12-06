//go:build unix && !linux

package workspacefs

import (
	"os"
	"syscall"
)

func worktreeDiscardMount(_ string, info os.FileInfo) (uint64, error) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, ErrWorktreeDiscardMount
	}
	return uint64(stat.Dev), nil
}
