//go:build linux || darwin

package skills

import (
	"os"
	"syscall"
)

// Nonblocking opens prevent a swapped FIFO from hanging before fstat validation.
const readFlags = syscall.O_NONBLOCK | syscall.O_NOCTTY
const supportedPlatform = true

func safeImportEntry(parent, entry os.FileInfo) bool {
	dir := parent.Sys().(*syscall.Stat_t)
	file := entry.Sys().(*syscall.Stat_t)
	return dir.Dev == file.Dev && (entry.IsDir() || file.Nlink == 1)
}
